package service

// CN 供应商探测端点的出站 URL 安全策略校验（配额/余额探测共用）。
//
// 背景（review B4）：这两条探测路径会把账号 API key 发往 base_url 衍生端点，
// 此前完全绕过 security.url_allowlist——在加固部署里构成任意外发与内网探测
// 面（本项目此前发生过账号测试 SSRF 生产事件）。与网关转发
// （validateUpstreamBaseURL）、Grok 探测（grokOperatorPolicyValidator）一致，
// 探测发起前必须过同一套运营者策略。

import "github.com/Wei-Shaw/sub2api/internal/config"

// cnValidateProbeURL 按全局出站 URL 安全策略校验探测端点，返回规范化 URL。
// 白名单开启时强制 UpstreamHosts（阻断私网与未列名主机）；关闭时仅做格式
// 校验（HTTP 允许与否跟随配置）；cfg 为 nil 时退化为纯格式校验。
// 规则本身在 ValidateOperatorOutboundURL，运营中心的上游渠道共用同一份。
func cnValidateProbeURL(cfg *config.Config, raw string) (string, error) {
	return ValidateOperatorOutboundURL(cfg, "probe", raw)
}

// cnProbeAllowsPrivateHosts 与 cnValidateProbeURL 保持同一套私网放行口径：
// 分站自营账号恒拒绝私网，主站账号在白名单开启时看 AllowPrivateHosts、
// 白名单关闭时看 UpstreamChannelAllowPrivateHosts。
func cnProbeAllowsPrivateHosts(cfg *config.Config, account *Account) bool {
	if account != nil && account.SubsiteID != nil {
		return false
	}
	if cfg == nil {
		return false
	}
	if cfg.Security.URLAllowlist.Enabled {
		return cfg.Security.URLAllowlist.AllowPrivateHosts
	}
	return cfg.Security.URLAllowlist.UpstreamChannelAllowPrivateHosts
}
