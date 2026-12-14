package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/chanshui"
)

// runChanshuiPlan owns the per-plan audit lifecycle: create, poll, decide and
// persist. Decisions use their own statuses and per-plan scheduling ownership.
func (s *ScheduledTestRunnerService) runChanshuiPlan(ctx context.Context, plan *ScheduledTestPlan) (*ScheduledTestResult, time.Duration, error) {
	repo, ok := s.planRepo.(ScheduledChanshuiRepository)
	if !ok {
		return nil, 0, fmt.Errorf("audit state storage unavailable")
	}
	state, err := repo.GetChanshuiAudit(ctx, plan.ID)
	if err != nil {
		return nil, 0, fmt.Errorf("cannot load audit state")
	}
	client := s.chanshuiClient
	if client == nil {
		client = newCustomUsageClient()
	}
	now := time.Now()
	isSubsitePlan := plan.SubsiteID != nil
	if isSubsitePlan {
		ctx = WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(ctx))
	}
	finish := func(status, message string, data map[string]any, secret string) (*ScheduledTestResult, time.Duration, error) {
		started := now
		report := map[string]any{"provider": QualityProviderChanshui}
		if state != nil {
			started = state.StartedAt
			report["audit_id"] = state.ID
			report["expires_at"] = state.ExpiresAt
			report["skipped"] = state.Skipped
		}
		if data != nil {
			report["model"] = data["model"]
			report["verdict"] = data["verdict"]
			report["probes"] = data["probes"]
			report["audit_status"] = data["status"]
			// Chanshui marks an audit "partial" when some probes failed but the
			// report is final. Treat it as terminal so the decision runs on the
			// evidence we do have instead of resubmitting a fresh audit forever.
			if auditStatus, _ := data["status"].(string); auditStatus == "done" || auditStatus == "partial" {
				decision := ChanshuiDecision{Status: "unknown", Reason: "检测期间配置发生变化，下一轮按当前停止条件重新判断"}
				if state != nil && state.DecisionConfigHash != "" && state.DecisionConfigHash == chanshuiDecisionConfigHash(plan) {
					decision = chanshui.EvaluateStopCondition(plan.ModelID, plan.QualityConfig, data)
				}
				report["decision"] = decision
				status = decision.Status
				message = decision.Reason
			}
		}
		fingerprint := ""
		if state != nil {
			fingerprint = state.KeyFingerprint
		}
		safe := chanshui.Redact(report, secret, fingerprint)
		raw, marshalErr := json.Marshal(safe)
		if marshalErr != nil {
			return nil, 0, fmt.Errorf("cannot encode audit report")
		}
		// State is cleared only AFTER the result has been durably saved by the runner.
		finished := time.Now()
		return &ScheduledTestResult{Status: status, ResponseText: string(raw), ErrorMessage: message, StartedAt: started, FinishedAt: finished, LatencyMs: finished.Sub(started).Milliseconds()}, 0, nil
	}
	if state != nil {
		if state.ID == "" && state.Status == "submitting" {
			return finish("unknown", "上次掺水提交在保存检测编号前中断，结果不确定；本轮不重复创建。", nil, "")
		}
		if now.Unix() >= state.ExpiresAt {
			return finish("unknown", "掺水检测已超过结果有效期，未重新创建检测。", nil, "")
		}
		pollOrigin := state.ServiceURL
		if isSubsitePlan {
			pollOrigin = DefaultChanshuiBaseURL
		}
		pollURL, urlErr := chanshui.PollURL(pollOrigin, state.PollURL, state.ID)
		if urlErr != nil {
			return finish("unknown", "掺水轮询地址未通过同源校验。", nil, "")
		}
		code, headers, data, pollErr := chanshui.Exchange(ctx, client, http.MethodGet, pollURL, nil)
		if code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable {
			return nil, chanshui.RetryAfter(headers.Get("Retry-After")), nil
		}
		if code == http.StatusNotFound || code == http.StatusGone {
			return finish("unknown", "掺水检测不存在或已过期（结果保留24小时，服务重启后可能丢失）；未重试失败项。", nil, "")
		}
		if pollErr != nil || code >= 500 {
			return nil, time.Minute, nil
		}
		if code != http.StatusOK {
			return finish("unknown", fmt.Sprintf("掺水轮询返回 HTTP %d。", code), nil, "")
		}
		id, _ := data["id"].(string)
		status, _ := data["status"].(string)
		if id != state.ID || !chanshuiPollStatusTerminal(status) {
			return finish("unknown", "掺水返回了无法识别的任务状态。", nil, "")
		}
		if chanshuiPollStatusPending(status) {
			state.Status = status
			if err := repo.SetChanshuiAudit(ctx, plan.ID, state); err != nil {
				return nil, 0, fmt.Errorf("cannot persist audit progress")
			}
			return nil, time.Minute, nil
		}
		secret := ""
		if s.accountTestSvc != nil && s.accountTestSvc.accountRepo != nil {
			if a, e := s.accountTestSvc.accountRepo.GetByID(ctx, plan.AccountID); e == nil && a != nil {
				secret = a.GetCredential("api_key")
			}
		}
		return finish("completed", "掺水检测完成。", data, secret)
	}
	if s.accountTestSvc == nil || s.accountTestSvc.accountRepo == nil {
		return nil, 0, fmt.Errorf("account reader unavailable")
	}
	account, err := s.accountTestSvc.accountRepo.GetByID(ctx, plan.AccountID)
	if err != nil {
		return finish("unknown", "无法读取被测账号。", nil, "")
	}
	if account != nil && account.SubsiteID != nil {
		isSubsitePlan = true
		ctx = WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(ctx))
	}
	copyPlan := *plan
	if isSubsitePlan {
		copyPlan.QualityConfig.BaseURL = DefaultChanshuiBaseURL
	}
	if err := normalizeScheduledQualityProvider(&copyPlan); err != nil {
		return finish("unknown", err.Error(), nil, "")
	}
	if isSubsitePlan {
		copyPlan.QualityConfig.BaseURL = DefaultChanshuiBaseURL
	}
	upstream, key, protocol, err := chanshuiUpstreamForContext(ctx, account, copyPlan.QualityConfig)
	if err != nil {
		return finish("unknown", err.Error(), nil, "")
	}
	var claimedSubsiteID int64
	if isSubsitePlan {
		if isSubsiteAuditCreateDeferred(ctx) {
			return nil, SubsiteScheduledTestDeferDelay, nil
		}
		var subID int64
		if plan.SubsiteID != nil {
			subID = *plan.SubsiteID
		} else if account != nil && account.SubsiteID != nil {
			subID = *account.SubsiteID
		}
		if subID > 0 {
			gateRepo, hasGate := s.planRepo.(ScheduledSubsiteAuditGateRepository)
			if !hasGate {
				return nil, 0, fmt.Errorf("subsite audit rate limiter unavailable")
			}
			claimed, gateErr := gateRepo.ClaimSubsiteAuditGate(ctx, subID, SubsiteScheduledTestAuditCooldown)
			if gateErr != nil {
				return nil, 0, fmt.Errorf("subsite audit rate limiter unavailable")
			}
			if !claimed {
				return nil, SubsiteScheduledTestDeferDelay, nil
			}
			claimedSubsiteID = subID
		}
	}
	allowed, err := repo.ReserveChanshuiCreate(ctx)
	if err != nil {
		if claimedSubsiteID > 0 {
			if releaser, ok := s.planRepo.(interface {
				ReleaseSubsiteAuditGate(context.Context, int64) error
			}); ok {
				_ = releaser.ReleaseSubsiteAuditGate(ctx, claimedSubsiteID)
			}
		}
		return nil, 0, fmt.Errorf("audit submission rate limiter unavailable")
	}
	if !allowed {
		if claimedSubsiteID > 0 {
			if releaser, ok := s.planRepo.(interface {
				ReleaseSubsiteAuditGate(context.Context, int64) error
			}); ok {
				_ = releaser.ReleaseSubsiteAuditGate(ctx, claimedSubsiteID)
			}
			return nil, SubsiteScheduledTestDeferDelay, nil
		}
		return nil, time.Minute, nil
	}
	sections := any("all")
	if len(copyPlan.QualityConfig.Sections) > 0 {
		sections = copyPlan.QualityConfig.Sections
	}
	payload := map[string]any{"base_url": upstream, "api_key": key, "model": plan.ModelID, "protocol": protocol, "timeout": copyPlan.QualityConfig.Timeout, "sections": sections}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("cannot encode audit request")
	}
	endpoint := strings.TrimRight(copyPlan.QualityConfig.BaseURL, "/") + "/api/v1/audits"
	// Persist the non-secret intent before the non-idempotent POST. A crash after
	// remote acceptance but before storing its ID must not resubmit the same run.
	state = &ChanshuiAuditState{Status: "submitting", ServiceURL: copyPlan.QualityConfig.BaseURL, StartedAt: now, ExpiresAt: now.Add(24 * time.Hour).Unix(), KeyFingerprint: chanshui.Fingerprint(key), DecisionConfigHash: chanshuiDecisionConfigHash(&copyPlan)}
	if err := repo.SetChanshuiAudit(ctx, plan.ID, state); err != nil {
		return nil, 0, fmt.Errorf("cannot persist audit submission intent")
	}
	code, headers, data, createErr := chanshui.Exchange(ctx, client, http.MethodPost, endpoint, body)
	if code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable {
		wait := chanshui.RetryAfter(headers.Get("Retry-After"))
		if err := repo.DelayChanshuiCreate(ctx, wait); err != nil {
			return nil, 0, fmt.Errorf("cannot persist audit Retry-After")
		}
		if err := repo.SetChanshuiAudit(ctx, plan.ID, nil); err != nil {
			return nil, 0, fmt.Errorf("cannot clear rejected audit intent")
		}
		return nil, wait, nil
	}
	if createErr != nil {
		return finish("unknown", "掺水创建结果不确定，本轮不重复提交。", nil, key)
	}
	if code != http.StatusAccepted {
		return finish("unknown", fmt.Sprintf("掺水创建返回 HTTP %d，本轮不重试。", code), nil, key)
	}
	id, _ := data["id"].(string)
	poll, _ := data["poll_url"].(string)
	expires, _ := data["expires_at"].(float64)
	status, _ := data["status"].(string)
	pollURL, err := chanshui.PollURL(copyPlan.QualityConfig.BaseURL, poll, id)
	if err != nil || expires <= float64(now.Unix()) || !chanshuiPollStatusTerminal(status) {
		return finish("unknown", "掺水创建响应缺少有效的检测编号、轮询地址、状态或有效期；本轮不重复提交。", nil, key)
	}
	state = &ChanshuiAuditState{ID: id, PollURL: pollURL, ServiceURL: copyPlan.QualityConfig.BaseURL, StartedAt: now, ExpiresAt: int64(expires), KeyFingerprint: chanshui.Fingerprint(key), Status: status, Skipped: chanshui.Redact(data["skipped"], key, ""), DecisionConfigHash: chanshuiDecisionConfigHash(&copyPlan)}
	if err := repo.SetChanshuiAudit(ctx, plan.ID, state); err != nil {
		return finish("unknown", "掺水已接受任务，但本地保存轮询状态失败；本轮不重复提交。", nil, key)
	}
	return nil, time.Minute, nil
}

// chanshuiPollStatus reports whether a poll status can be handled. "partial"
// and the explicit failure statuses are terminal: the audit will never advance
// again, so polling forever only hides the real reason.
func chanshuiPollStatusTerminal(status string) bool {
	switch status {
	case "queued", "running", "done", "partial", "error", "failed":
		return true
	default:
		return false
	}
}

// chanshuiPollStatusPending reports whether a terminal-less status still needs
// another poll round.
func chanshuiPollStatusPending(status string) bool {
	return status == "queued" || status == "running"
}
