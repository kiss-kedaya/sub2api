package handler

import (
	"context"
	"errors"
	"time"

	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type keyRouteBillingProvider interface {
	balancePreauthorizationPricingProvider
	ResolveAPIKeyRouteSubscription(context.Context, *service.APIKey, *service.UserSubscription) (*service.UserSubscription, error)
	ResolveChannelMapping(context.Context, int64, string) service.ChannelMappingResult
	ReplaceModelInBody([]byte, string) []byte
	RebindKeyRouteProfitControl(context.Context, *int64) context.Context
}

type keyRouteEligibilityChecker interface {
	CheckAPIKeyRouteEligibility(context.Context, *service.User, *service.APIKey, *service.Group, *service.UserSubscription, string) error
}

type keyRouteBinding struct {
	Previous       *service.APIKey
	Selected       *service.APIKey
	Subscription   **service.UserSubscription
	Mapping        *service.ChannelMappingResult
	Guard          **service.BalancePreauthorizationGuard
	Body           []byte
	Model          string
	PricingAt      time.Time
	PerRequest     *service.PerRequestPreauthorizationEstimate
	FixedRequestID string
	FixedAmount    func(context.Context, *service.APIKey) (float64, error)
}

const checkedKeyRouteGroupsKey = "gateway.checked_key_route_groups"

type selectedKeyRouteContextKey struct{}

func deferKeyRoutePreauthorization(ctx context.Context, key *service.APIKey) bool {
	if len(key.CandidateGroupIDs()) <= 1 {
		return false
	}
	if ctx == nil {
		return true
	}
	groupID, _ := ctx.Value(selectedKeyRouteContextKey{}).(int64)
	return key.GroupID == nil || groupID != *key.GroupID
}

func resolveChannelMappingPtr(
	ctx context.Context,
	resolver interface {
		ResolveChannelMapping(context.Context, int64, string) service.ChannelMappingResult
	},
	groupID *int64,
	model string,
) service.ChannelMappingResult {
	if resolver == nil || groupID == nil {
		return service.ChannelMappingResult{MappedModel: model}
	}
	return resolver.ResolveChannelMapping(ctx, *groupID, model)
}

func keyRouteGroupChanged(previous, selected *service.APIKey) bool {
	return previous != nil && selected != nil && previous.GroupID != nil && selected.GroupID != nil && *previous.GroupID != *selected.GroupID
}

func keyRouteRequiresPreauthorization(ctx context.Context, preauthorizer balancePreauthorizer, key *service.APIKey, subscription *service.UserSubscription) bool {
	if preauthorizer == nil {
		return false
	}
	return requiresGatewayPreauthorization(ctx, preauthorizer, service.BalancePreauthorizationBillingType(key, subscription))
}

func (h *OpenAIGatewayHandler) bindSelectedKeyRoute(c *gin.Context, binding keyRouteBinding) error {
	return bindSelectedKeyRoute(c, h.gatewayService, h.billingCacheService, h.balancePreauthorizer, binding)
}

func (h *GatewayHandler) bindSelectedKeyRoute(c *gin.Context, binding keyRouteBinding) error {
	return bindSelectedKeyRoute(c, h.gatewayService, h.billingCacheService, h.balancePreauthorizer, binding)
}

// Keep the selected billing identity, forwarding policy and hold in the same
// request context. Account retries inside a group do not repeat admission.
func bindSelectedKeyRoute(c *gin.Context, gateway keyRouteBillingProvider, billing keyRouteEligibilityChecker, preauthorizer balancePreauthorizer, binding keyRouteBinding) error {
	previous, selected := binding.Previous, binding.Selected
	if err := service.CheckSecurityPenaltySelectedGroup(c.Request.Context(), selected); err != nil {
		return err
	}
	if selected == nil || previous == nil || selected.GroupID == nil || previous.GroupID == nil {
		return nil
	}
	changed := keyRouteGroupChanged(previous, selected)
	if !changed && !deferKeyRoutePreauthorization(c.Request.Context(), selected) && !deferKeyRoutePreauthorization(c.Request.Context(), previous) {
		return nil
	}
	ctx := service.ContextWithAPIKeyRoute(c.Request.Context(), selected)
	ctx = context.WithValue(ctx, selectedKeyRouteContextKey{}, *selected.GroupID)
	if changed {
		ctx = gateway.RebindKeyRouteProfitControl(ctx, selected.GroupID)
		if selected.Group != nil && selected.Group.IsSelfOperated() {
			if selected.TeamID != nil && *selected.TeamID > 0 {
				return service.ErrTeamSelfOperatedNotSupported
			}
			var selfOpSnap *service.SubsiteSelfOperatedSnapshot
			if resolver, ok := gateway.(interface {
				ResolveSelfOperatedSnapshot(context.Context, *service.APIKey, *service.Group) *service.SubsiteSelfOperatedSnapshot
			}); ok && resolver != nil {
				selfOpSnap = resolver.ResolveSelfOperatedSnapshot(ctx, selected, selected.Group)
			} else {
				selfOpSnap = service.ResolveSubsiteSelfOperatedSnapshot(selected.Group, nil)
			}
			ctx = service.WithSubsiteSelfOperatedSnapshot(ctx, selfOpSnap)
		} else {
			ctx = service.ClearSubsiteSelfOperatedSnapshot(ctx)
		}
	} else if selected.Group != nil && !selected.Group.IsSelfOperated() {
		ctx = service.ClearSubsiteSelfOperatedSnapshot(ctx)
	}
	var currentSubscription *service.UserSubscription
	if binding.Subscription != nil {
		currentSubscription = *binding.Subscription
	}
	subscription, err := gateway.ResolveAPIKeyRouteSubscription(ctx, selected, currentSubscription)
	if err != nil {
		return err
	}
	checked, _ := c.Get(checkedKeyRouteGroupsKey)
	groups, _ := checked.(map[int64]struct{})
	if groups == nil {
		groups = map[int64]struct{}{*previous.GroupID: {}}
		c.Set(checkedKeyRouteGroupsKey, groups)
	}
	if _, ok := groups[*selected.GroupID]; !ok && billing != nil {
		if err := billing.CheckAPIKeyRouteEligibility(ctx, selected.User, selected, selected.Group, subscription, service.QuotaPlatform(ctx, selected)); err != nil {
			return err
		}
		groups[*selected.GroupID] = struct{}{}
	}
	var inflightRollback func()
	if changed {
		if billingSvc, ok := billing.(*service.BillingCacheService); ok && billingSvc != nil {
			if estimator, ok := gateway.(inflightReservationEstimator); ok && estimator != nil {
				var adjustErr error
				ctx, inflightRollback, adjustErr = adjustInflightReservationForKeyRoute(ctx, c, billingSvc, estimator, selected, subscription)
				if adjustErr != nil {
					return adjustErr
				}
			}
		}
	}
	var mapping service.ChannelMappingResult
	if binding.Mapping != nil {
		mapping = resolveChannelMappingPtr(ctx, gateway, selected.GroupID, binding.Model)
	}
	if binding.Guard != nil && *binding.Guard != nil && !(*binding.Guard).MatchesSelfOperatedPolicy(selected.Group) {
		if refundErr := (*binding.Guard).Refund(ctx); refundErr != nil && !errors.Is(refundErr, service.ErrBalancePreauthorizationAlreadyFinalized) {
			if inflightRollback != nil {
				inflightRollback()
			}
			return refundErr
		}
		*binding.Guard = nil
		ctx = service.ContextWithoutBalancePreauthorizationGuard(ctx)
	}
	if binding.Guard != nil && (*binding.Guard != nil || keyRouteRequiresPreauthorization(ctx, preauthorizer, selected, subscription)) {
		if binding.FixedAmount != nil {
			if *binding.Guard == nil {
				amount, amountErr := binding.FixedAmount(ctx, selected)
				if amountErr != nil {
					if inflightRollback != nil {
						inflightRollback()
					}
					return amountErr
				}
				guard, preauthErr := preauthorizeFixedAmountGatewayRequest(
					ctx, preauthorizer, selected, subscription, binding.FixedRequestID, binding.Body, amount,
				)
				if preauthErr != nil {
					if inflightRollback != nil {
						inflightRollback()
					}
					return preauthErr
				}
				*binding.Guard = guard
			} else if service.BalancePreauthorizationBillingType(selected, subscription) == service.BillingTypeBalance {
				amount, amountErr := binding.FixedAmount(ctx, selected)
				if amountErr != nil {
					if inflightRollback != nil {
						inflightRollback()
					}
					return amountErr
				}
				if topUpErr := (*binding.Guard).TopUpFixedAmount(ctx, amount); topUpErr != nil {
					if inflightRollback != nil {
						inflightRollback()
					}
					return topUpErr
				}
			}
			if *binding.Guard != nil {
				ctx = service.ContextWithBalancePreauthorizationGuard(ctx, *binding.Guard)
			}
		} else {
			body := binding.Body
			if mapping.Mapped {
				body = gateway.ReplaceModelInBody(body, mapping.MappedModel)
			}
			model := service.BalancePreauthorizationBillingModel(binding.Model, mapping)
			tier := gjson.GetBytes(body, "service_tier").String()
			if selected.Group != nil && selected.Group.ForceOpenAIFast && selected.Group.Platform == service.PlatformOpenAI {
				tier = "priority"
			}
			if *binding.Guard == nil {
				var guard *service.BalancePreauthorizationGuard
				if binding.PerRequest == nil {
					guard, err = preauthorizeTextGatewayRequestWithID(ctx, binding.FixedRequestID, preauthorizer, gateway, selected, subscription, body, model, binding.PricingAt, tier)
				} else {
					guard, err = preauthorizePerRequestGatewayRequest(ctx, preauthorizer, gateway, selected, subscription, body, model, binding.PricingAt, *binding.PerRequest)
				}
				if err != nil {
					if inflightRollback != nil {
						inflightRollback()
					}
					return err
				}
				*binding.Guard = guard
			} else {
				estimate := service.EstimateBalancePreauthorizationTokensForContext(ctx, body)
				costInput := gateway.BalancePreauthorizationCostInput(ctx, selected, model, binding.PricingAt, tier)
				if binding.PerRequest != nil {
					costInput = balancePreauthorizationPerRequestCostInput(ctx, gateway, selected, model, binding.PricingAt, tier, *binding.PerRequest)
				}
				request := service.BalancePreauthorizationRequest{
					APIKeyID: selected.ID, UserID: selected.UserID, TeamID: selected.TeamID,
					BillingType:        service.BalancePreauthorizationBillingType(selected, subscription),
					BillableInputBytes: len(body), EstimatedInputTokens: estimate.InputTokens,
					InitialOutputWindowTokens: estimate.OutputTokens,
					CostInput:                 costInput,
				}
				if request.UserID <= 0 && selected.User != nil {
					request.UserID = selected.User.ID
				}
				if binding.PerRequest != nil {
					request.EstimateKind = service.PreauthorizationEstimatePerRequest
					request.PerRequestEstimate = *binding.PerRequest
				}
				if err := (*binding.Guard).RepriceForRoute(ctx, request); err != nil {
					if inflightRollback != nil {
						inflightRollback()
					}
					return err
				}
			}
			if *binding.Guard != nil {
				ctx = service.ContextWithBalancePreauthorizationGuard(ctx, *binding.Guard)
			}
		}
	}
	if binding.Mapping != nil {
		*binding.Mapping = mapping
	}
	if binding.Subscription != nil {
		*binding.Subscription = subscription
	}
	c.Set(string(middleware.ContextKeyAPIKey), selected)
	c.Set(string(middleware.ContextKeySubscription), subscription)
	c.Request = c.Request.WithContext(ctx)
	if service.InflightReservationFromContext(ctx) != nil {
		c.Set(service.UsageInflightRequestContextKey, ctx)
	}
	return nil
}

func releaseRejectedKeyRouteSelection(selection *service.AccountSelectionResult) {
	if selection != nil {
		selection.ReleaseRouteProbe()
		if selection.ReleaseFunc != nil {
			selection.ReleaseFunc()
		}
	}
}
