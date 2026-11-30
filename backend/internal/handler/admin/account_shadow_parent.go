package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// enrichShadowParentInfo 把母账号的展示信息回填到影子行的 parent_* 字段。
// 纯函数：仅依赖传入的母账号 map，便于单测；非影子或母账号缺失时优雅留空。
func enrichShadowParentInfo(items []AccountWithConcurrency, parents map[int64]*service.Account) {
	for i := range items {
		a := items[i].Account
		if a == nil || a.ParentAccountID == nil {
			continue
		}
		p := parents[*a.ParentAccountID]
		if p == nil {
			continue
		}
		a.ParentEmail = p.GetCredential("email")
		a.ParentPlanType = p.GetCredential("plan_type")
		a.ParentSubscriptionExpiresAt = p.GetCredential("subscription_expires_at")
		a.ParentChatGPTAccountID = p.GetCredential("chatgpt_account_id")
		a.ParentPrivacyMode = p.GetExtraString("privacy_mode")
	}
}

// fetchShadowParentsMap 一次批量解析影子行母账号映射（避免 N+1）；解析失败时优雅降级返回 nil。
func (h *AccountHandler) fetchShadowParentsMap(ctx context.Context, parentIDs []int64) map[int64]*service.Account {
	if h == nil || h.adminService == nil || len(parentIDs) == 0 {
		return nil
	}
	parents, err := h.adminService.GetAccountsByIDs(ctx, parentIDs)
	if err != nil || len(parents) == 0 {
		return nil
	}
	pmap := make(map[int64]*service.Account, len(parents))
	for _, p := range parents {
		pmap[p.ID] = p
	}
	return pmap
}
