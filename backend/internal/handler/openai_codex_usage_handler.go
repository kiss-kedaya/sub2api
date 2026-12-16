package handler

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	codexUsageMePeriodMonth = "month"
	codexUsageMeUnitUSD     = "usd"
)

type codexUsageAmount struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}

type codexUsagePeriod struct {
	Period              string            `json:"period"`
	PeriodStart         int64             `json:"period_start"`
	PeriodEnd           int64             `json:"period_end"`
	CurrentUsageAmount  codexUsageAmount  `json:"current_usage_amount"`
	EffectiveUsageLimit *codexUsageAmount `json:"effective_usage_limit"`
}

type codexUsageMeResponse struct {
	Reached      bool               `json:"reached"`
	UsagePeriods []codexUsagePeriod `json:"usage_periods"`
}

// codexUsageMeNowFunc allows deterministic UTC clock injection in unit tests.
var codexUsageMeNowFunc = func() time.Time {
	return time.Now().UTC()
}

// CodexUsageMe serves GET /v1/usage/me (and alias GET /usage/me) for Codex 0.178+
// gateway spend tracking and 70%/85% warnings (codex-api/src/endpoint/usage.rs).
//
// Auth & tenant isolation:
//   - Protected by the standard API key auth middleware (active-subsite host
//     isolation, disabled/expired key rejection, IP ACL, inactive user/team,
//     and group availability checks all run before reaching this handler).
//   - Quota-exhausted or zero-balance keys are allowed through skipBilling so
//     Codex can read reached=true and display spend status accurately.
//   - White-label & privacy invariant: never exposes user identity, upstream
//     account cost, rate multipliers, or another tenant/subsite's data; when an
//     API key carries its own Quota > 0 (or is marked quota_exhausted), the
//     owner's wallet balance amount is never exposed.
//   - Performance invariant: never full-table scans usage_logs; monthly usage
//     reuses GetAPIKeyUsageSummary (rollup + stats-cache backed) with a tight
//     query timeout budget.
func (h *GatewayHandler) CodexUsageMe(c *gin.Context) {
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	if apiKey.Status == service.StatusAPIKeyExpired || apiKey.IsExpired() {
		h.errorResponse(c, http.StatusForbidden, "permission_error", "API key 已过期")
		return
	}
	if !apiKey.IsActive() && apiKey.Status != service.StatusAPIKeyQuotaExhausted {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "API key is disabled")
		return
	}

	now := codexUsageMeNowFunc().UTC()
	monthStart, monthEnd := codexUsageUTCMonthWindow(now)

	writeResp := func(reached bool, currentUsage float64, limit *float64) {
		var limitAmount *codexUsageAmount
		if limit != nil {
			limitAmount = &codexUsageAmount{
				Amount: formatCodexUSDAmount(*limit),
				Unit:   codexUsageMeUnitUSD,
			}
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("Vary", "Authorization")
		c.JSON(http.StatusOK, codexUsageMeResponse{
			Reached: reached,
			UsagePeriods: []codexUsagePeriod{
				{
					Period:      codexUsageMePeriodMonth,
					PeriodStart: monthStart.Unix(),
					PeriodEnd:   monthEnd.Unix(),
					CurrentUsageAmount: codexUsageAmount{
						Amount: formatCodexUSDAmount(currentUsage),
						Unit:   codexUsageMeUnitUSD,
					},
					EffectiveUsageLimit: limitAmount,
				},
			},
		})
	}

	if h.cfg != nil && h.cfg.RunMode == config.RunModeSimple {
		writeResp(false, 0, nil)
		return
	}

	ctx := c.Request.Context()

	// 1. Key-scoped quota mode (Quota > 0): strictly report the key's own quota
	//    usage and cap so the owner's account wallet amount is never leaked.
	if apiKey.Quota > 0 {
		currentUsage := max(0.0, apiKey.QuotaUsed)
		limit := apiKey.Quota
		keyExhausted := apiKey.Status == service.StatusAPIKeyQuotaExhausted || apiKey.IsQuotaExhausted()
		if keyExhausted {
			writeResp(true, currentUsage, &limit)
			return
		}
		_, _, fundsExhausted, err := h.codexUsageMeFundingState(c, ctx, apiKey, now)
		if err != nil {
			h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to load usage limit")
			return
		}
		writeResp(fundsExhausted, currentUsage, &limit)
		return
	}

	// 2. Unrestricted key explicitly marked quota_exhausted (edge case when admin
	//    clears Quota after exhaustion): mirror /v1/sub2api/account isolation and
	//    do not read or expose the owner's wallet balance.
	if apiKey.Status == service.StatusAPIKeyQuotaExhausted {
		currentUsage := h.loadCodexUsageMeMonthlySpend(ctx, apiKey.ID, monthStart, monthEnd)
		writeResp(true, currentUsage, nil)
		return
	}

	// 3. Subscription group with explicit monthly USD cap: use the subscription's
	//    monthly counter and limit directly (zero usage_logs query needed).
	if !isTeamAPIKey(apiKey) && apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
		sub, hasSub := middleware2.GetSubscriptionFromContext(c)
		if !hasSub || sub == nil {
			zero := 0.0
			writeResp(true, 0, &zero)
			return
		}
		effectiveSub := lazyResetSubscriptionUsageAt(apiKey.Group, sub, now)
		remaining := h.calculateSubscriptionRemainingFromEffective(apiKey.Group, &effectiveSub)
		if apiKey.Group.HasMonthlyLimit() {
			currentUsage := max(0.0, effectiveSub.MonthlyUsageUSD)
			limit := *apiKey.Group.MonthlyLimitUSD
			reached := !sub.IsActive() || remaining == 0 || currentUsage >= limit
			writeResp(reached, currentUsage, &limit)
			return
		}
		currentUsage := h.loadCodexUsageMeMonthlySpend(ctx, apiKey.ID, monthStart, monthEnd)
		if !sub.IsActive() {
			limit := currentUsage
			writeResp(true, currentUsage, &limit)
			return
		}
		if remaining < 0 {
			writeResp(false, currentUsage, nil)
			return
		}
		reached := remaining <= 0
		avail := max(0.0, remaining)
		if reached {
			avail = 0
		}
		limit := currentUsage + avail
		writeResp(reached, currentUsage, &limit)
		return
	}

	// 4. Unrestricted wallet / team / self-operated bonus_only key:
	//    current_usage_amount = this key's UTC calendar month actual billed USD,
	//    effective_usage_limit = current_usage_amount + max(0, availableBalance).
	avail, hasLimit, fundsExhausted, err := h.codexUsageMeFundingState(c, ctx, apiKey, now)
	if err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to load usage limit")
		return
	}
	currentUsage := h.loadCodexUsageMeMonthlySpend(ctx, apiKey.ID, monthStart, monthEnd)
	if !hasLimit {
		writeResp(fundsExhausted, currentUsage, nil)
		return
	}
	if fundsExhausted {
		avail = 0
	}
	limit := currentUsage + max(0.0, avail)
	writeResp(fundsExhausted, currentUsage, &limit)
}

func (h *GatewayHandler) loadCodexUsageMeMonthlySpend(ctx context.Context, apiKeyID int64, monthStart, monthEnd time.Time) float64 {
	if h == nil || h.usageService == nil || apiKeyID <= 0 {
		return 0
	}
	statsCtx, cancel := context.WithTimeout(ctx, keyInfoQueryBudget)
	defer cancel()
	summary, err := h.usageService.GetAPIKeyUsageSummary(statsCtx, apiKeyID, monthStart, monthEnd)
	if err != nil || summary == nil || math.IsNaN(summary.ActualCost) || math.IsInf(summary.ActualCost, 0) || summary.ActualCost <= 0 {
		return 0
	}
	return summary.ActualCost
}

// codexUsageMeFundingState resolves the authoritative remaining USD funds and
// reached status for apiKey using the same funding boundaries enforced by
// api_key_auth.go (team wallet -> subscription -> self-operated bonus_only ->
// personal wallet).
func (h *GatewayHandler) codexUsageMeFundingState(
	c *gin.Context,
	ctx context.Context,
	apiKey *service.APIKey,
	now time.Time,
) (available float64, hasLimit bool, exhausted bool, err error) {
	// Team API keys strictly read team wallet & team/member caps; never fall back
	// to the creator's personal balance.
	if isTeamAPIKey(apiKey) {
		var balance float64
		if h.apiKeyService != nil {
			walletCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyInfoQueryBudget)
			wallet, loadErr := h.apiKeyService.GetTeamWallet(walletCtx, *apiKey.TeamID)
			cancel()
			if loadErr != nil {
				return 0, true, true, loadErr
			}
			if wallet == nil {
				return 0, true, true, errors.New("team wallet unavailable")
			}
			balance = wallet.Balance
		} else if apiKey.Team != nil {
			balance = apiKey.Team.Balance
		} else {
			return 0, true, true, nil
		}
		if balance <= 0 || !isTeamKeyUsable(apiKey) {
			return 0, true, true, nil
		}
		avail := balance
		if apiKey.TeamMember != nil && apiKey.TeamMember.QuotaLimit > 0 {
			memberRem := max(0.0, apiKey.TeamMember.QuotaLimit-apiKey.TeamMember.QuotaUsed)
			if memberRem < avail {
				avail = memberRem
			}
		}
		if apiKey.Team != nil {
			if apiKey.Team.DailyLimitUSD != nil && *apiKey.Team.DailyLimitUSD > 0 {
				dailyRem := max(0.0, *apiKey.Team.DailyLimitUSD-apiKey.Team.EffectiveDailyUsage())
				if dailyRem < avail {
					avail = dailyRem
				}
			}
			if apiKey.Team.MonthlyLimitUSD != nil && *apiKey.Team.MonthlyLimitUSD > 0 {
				monthlyRem := max(0.0, *apiKey.Team.MonthlyLimitUSD-apiKey.Team.EffectiveMonthlyUsage())
				if monthlyRem < avail {
					avail = monthlyRem
				}
			}
		}
		return avail, true, avail <= 0, nil
	}

	// Subscription group check (when called from the Quota > 0 branch).
	if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
		sub, hasSub := middleware2.GetSubscriptionFromContext(c)
		if !hasSub || sub == nil || !sub.IsActive() {
			return 0, true, true, nil
		}
		effectiveSub := lazyResetSubscriptionUsageAt(apiKey.Group, sub, now)
		remaining := h.calculateSubscriptionRemainingFromEffective(apiKey.Group, &effectiveSub)
		if remaining < 0 {
			return 0, false, false, nil
		}
		return max(0.0, remaining), true, remaining <= 0, nil
	}

	// Self-operated bonus_only group strictly reads the subsite bonus wallet and
	// ignores users.balance.
	if snap, ok := service.SubsiteSelfOperatedSnapshotFromContext(ctx); ok && service.IsSelfOperatedBonusOnly(snap) {
		if apiKey.User != nil && apiKey.User.BalanceDisabled {
			return 0, true, true, nil
		}
		var bonusBalance float64
		if h.apiKeyService != nil {
			if subSvc := h.apiKeyService.SubsiteService(); subSvc != nil && subSvc.BonusRepository() != nil {
				balCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyInfoQueryBudget)
				balDec, balErr := subSvc.GetBonusBalanceCached(balCtx, snap.SubsiteID, apiKey.UserID)
				cancel()
				if balErr != nil {
					return 0, true, false, balErr
				}
				bonusBalance, _ = balDec.Float64()
			}
		}
		return max(0.0, bonusBalance), true, bonusBalance <= 0, nil
	}

	// Standard personal wallet mode.
	if apiKey.User != nil && apiKey.User.BalanceDisabled {
		return 0, true, true, nil
	}
	var balance float64
	switch {
	case h.apiKeyService != nil:
		walletCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyInfoQueryBudget)
		wallet, loadErr := h.apiKeyService.GetAccountWallet(walletCtx, apiKey.UserID)
		cancel()
		if loadErr != nil {
			return 0, true, true, loadErr
		}
		if wallet == nil {
			return 0, true, true, errors.New("account wallet unavailable")
		}
		balance = wallet.Balance
	case h.userService != nil:
		userCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyInfoQueryBudget)
		user, loadErr := h.userService.GetByID(userCtx, apiKey.UserID)
		cancel()
		if loadErr != nil {
			return 0, true, true, loadErr
		}
		if user == nil {
			return 0, true, true, errors.New("user account unavailable")
		}
		if user.BalanceDisabled {
			return 0, true, true, nil
		}
		balance = user.Balance
	case apiKey.User != nil:
		balance = apiKey.User.Balance
	default:
		return 0, true, true, nil
	}
	return max(0.0, balance), true, balance <= 0, nil
}

func codexUsageUTCMonthWindow(now time.Time) (time.Time, time.Time) {
	utcNow := now.UTC()
	start := time.Date(utcNow.Year(), utcNow.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	return start, end
}

// formatCodexUSDAmount formats a non-negative USD amount as a decimal string
// with a required decimal point and 2..6 fractional digits (within the 2..9
// fractional digit range accepted by codex-api/src/endpoint/usage.rs).
func formatCodexUSDAmount(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return "0.00"
	}
	s := decimal.NewFromFloat(v).Round(6).StringFixed(6)
	dot := strings.IndexByte(s, '.')
	if dot < 0 {
		return s + ".00"
	}
	end := len(s)
	for end > dot+3 && s[end-1] == '0' {
		end--
	}
	return s[:end]
}
