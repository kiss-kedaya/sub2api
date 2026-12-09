package handler

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	agentSetupPromptDefaultSiteName   = "AI API Gateway"
	agentSetupPromptCacheControl      = "public, max-age=300"
	agentSetupPromptFallbackCacheCtrl = "private, no-store"
	agentSetupPromptSettingsTimeout   = 2 * time.Second
)

var errAgentSetupPromptInsecureOrigin = errors.New("agent setup prompt requires an HTTPS gateway origin for TLS requests")

// AgentSetupPromptSettingsReader abstracts public branding reads for /agent-setup/prompt.md.
type AgentSetupPromptSettingsReader interface {
	GetPublicSettings(ctx context.Context) (*service.PublicSettings, error)
	GetFrontendURL(ctx context.Context) string
}

// AgentSetupPromptHandler serves the tenant-aware Markdown onboarding prompt
// at GET /agent-setup/prompt.md for AI coding agents (Claude Code, Codex,
// Cursor, OpenCode, Gemini CLI, etc.).
type AgentSetupPromptHandler struct {
	settings AgentSetupPromptSettingsReader
}

// NewAgentSetupPromptHandler creates a handler for GET /agent-setup/prompt.md.
func NewAgentSetupPromptHandler(settings AgentSetupPromptSettingsReader) *AgentSetupPromptHandler {
	return &AgentSetupPromptHandler{settings: settings}
}

// Get serves GET/HEAD /agent-setup/prompt.md as UTF-8 Markdown with strict
// multi-tenant white-label isolation (Vary: Host, zero main-site leakage on subsites).
func (h *AgentSetupPromptHandler) Get(c *gin.Context) {
	middleware.AppendVaryHeader(c, "Host")
	c.Header("X-Content-Type-Options", "nosniff")

	siteName, origin, noStore, err := h.resolveTenantIdentity(c)
	if err != nil {
		c.Header("Cache-Control", agentSetupPromptFallbackCacheCtrl)
		const errBody = "Agent setup prompt is temporarily unavailable: gateway HTTPS origin is not configured.\n"
		if c.Request != nil && c.Request.Method == http.MethodHead {
			c.Header("Content-Type", "text/plain; charset=utf-8")
			c.Header("Content-Length", strconv.Itoa(len(errBody)))
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.Data(http.StatusServiceUnavailable, "text/plain; charset=utf-8", []byte(errBody))
		return
	}
	if noStore {
		c.Header("Cache-Control", agentSetupPromptFallbackCacheCtrl)
	} else {
		c.Header("Cache-Control", agentSetupPromptCacheControl)
	}
	body := renderAgentSetupPromptMarkdown(siteName, origin)

	if c.Request != nil && c.Request.Method == http.MethodHead {
		c.Header("Content-Type", "text/markdown; charset=utf-8")
		c.Header("Content-Length", strconv.Itoa(len(body)))
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(body))
}

func (h *AgentSetupPromptHandler) resolveTenantIdentity(c *gin.Context) (siteName, origin string, noStore bool, err error) {
	if c != nil && c.Request != nil {
		if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.IsActive() {
			domain := sanitizeAgentPromptHost(tenant.Domain)
			name := sanitizeAgentPromptSiteName(tenant.SiteName)
			if name == "" || strings.EqualFold(name, "Sub2API") {
				name = domain
			}
			if name == "" {
				name = agentSetupPromptDefaultSiteName
			}
			if domain != "" {
				return name, "https://" + domain, false, nil
			}
			return name, resolveRequestOriginForPrompt(c), true, nil
		}
	}

	var configuredOrigin string
	if h != nil && h.settings != nil && c != nil && c.Request != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), agentSetupPromptSettingsTimeout)
		defer cancel()
		if pub, pubErr := h.settings.GetPublicSettings(ctx); pubErr == nil && pub != nil {
			siteName = sanitizeAgentPromptSiteName(pub.SiteName)
			if o := extractOriginForAgentPrompt(pub.APIBaseURL); o != "" {
				configuredOrigin = o
			}
		}
		if configuredOrigin == "" {
			if o := extractOriginForAgentPrompt(h.settings.GetFrontendURL(ctx)); o != "" {
				configuredOrigin = o
			}
		}
	}

	// Never emit plaintext http:// credential instructions in response to a TLS request.
	if configuredOrigin != "" && strings.HasPrefix(configuredOrigin, "http://") {
		if ip.IsContextHTTPS(c) {
			return "", "", true, errAgentSetupPromptInsecureOrigin
		}
		noStore = true
	}

	origin = configuredOrigin
	if origin == "" {
		origin = resolveRequestOriginForPrompt(c)
		noStore = true
	}
	if siteName == "" {
		if parsed, parseErr := url.Parse(origin); parseErr == nil && parsed.Host != "" {
			siteName = sanitizeAgentPromptHost(parsed.Host)
		}
	}
	if siteName == "" {
		siteName = agentSetupPromptDefaultSiteName
	}
	return siteName, origin, noStore, nil
}

func sanitizeAgentPromptSiteName(raw string) string {
	cleaned := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(raw)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	cleaned = strings.TrimSpace(cleaned)
	if len([]rune(cleaned)) > 80 {
		cleaned = string([]rune(cleaned)[:80])
	}
	return cleaned
}

func extractOriginForAgentPrompt(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := sanitizeAgentPromptHost(u.Host)
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func sanitizeAgentPromptHost(rawHost string) string {
	host := strings.TrimSpace(strings.ToLower(rawHost))
	if host == "" || len(host) > 255 {
		return ""
	}
	if strings.ContainsAny(host, "/\\@?#'\"<>[] \t\r\n") {
		return ""
	}
	hostname := host
	port := ""
	if strings.Contains(host, ":") {
		h, p, err := net.SplitHostPort(host)
		if err != nil || h == "" || p == "" {
			return ""
		}
		portNum, err := strconv.Atoi(p)
		if err != nil || portNum <= 0 || portNum > 65535 {
			return ""
		}
		hostname = h
		if portNum != 80 && portNum != 443 {
			port = strconv.Itoa(portNum)
		}
	}
	if strings.HasPrefix(hostname, ".") || strings.HasSuffix(hostname, ".") || strings.Contains(hostname, "..") {
		return ""
	}
	for i := 0; i < len(hostname); i++ {
		ch := hostname[i]
		valid := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-'
		if !valid {
			return ""
		}
	}
	if port != "" {
		return hostname + ":" + port
	}
	return hostname
}

func resolveRequestOriginForPrompt(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return "https://your-gateway.example.com"
	}
	host := sanitizeAgentPromptHost(c.Request.Host)
	if host == "" {
		return "https://your-gateway.example.com"
	}
	scheme := "http"
	if ip.IsContextHTTPS(c) {
		scheme = "https"
	}
	return scheme + "://" + host
}

func renderAgentSetupPromptMarkdown(siteName, origin string) string {
	return strings.NewReplacer(
		"{{SITE_NAME}}", siteName,
		"{{ORIGIN}}", origin,
	).Replace(agentSetupPromptMarkdownTemplate)
}

const agentSetupPromptMarkdownTemplate = `# {{SITE_NAME}} — AI Agent Onboarding Guide

You are helping the user connect their coding agent or SDK to **{{SITE_NAME}}** (` + "`{{ORIGIN}}`" + `).

## Operating Rules (Follow Strictly)
1. **Be concise**: keep replies short and scannable. Never dump long walls of text or raw JSON payloads. Ask at most 1–2 focused questions at a time.
2. **Never leak secrets**: NEVER echo full Personal API Keys (` + "`uak_...`" + `) or Gateway / Inference API Keys (` + "`sk-...`" + `) back into chat replies, logs, shell history notes, or git commits. Store credentials only in local user config/env files with restricted permissions (` + "`0600`" + `).
3. **Use real live data**: do NOT guess available groups, multipliers, or channel health. Query the live endpoints on ` + "`{{ORIGIN}}`" + ` first, then recommend the healthiest group for the user's workload.
4. **Distinguish the two key types clearly**:
   - **Personal API Key (` + "`uak_...`" + `, 个人接口密钥 — created on ` + "`{{ORIGIN}}/profile`" + `)**: used ONLY by you (the Agent) to call account, group, live channel monitor, model catalog, and optional key-management APIs under ` + "`/api/v1/*`" + `. NEVER configure a ` + "`uak_...`" + ` key inside an AI client as a model inference key.
   - **Gateway / Inference API Key (` + "`sk-...`" + `, 推理 API 密钥 — created on ` + "`{{ORIGIN}}/keys`" + `)**: bound to one or more groups and configured inside AI clients/SDKs (Claude Code, Codex, Cursor, OpenCode, Gemini CLI, etc.) for model inference under ` + "`/v1/*`" + ` and ` + "`/v1beta/*`" + `.

---

## Step 1 — Guide the User to Create & Send a Personal API Key (` + "`uak_...`" + `)
If the user has **not** provided a ` + "`uak_...`" + ` Personal API Key yet, reply concisely in the user's language with the exact direct link and click path below so they can create one and paste it back to you:

### How to Guide the User (Exact URL & Click Path)
- **Direct URL**: **{{ORIGIN}}/profile**
- **中文界面操作步骤（发给中文用户）**：
  1. 登录 **{{SITE_NAME}}**，点击左侧边栏或左下角账号菜单中的 **「个人资料」**（进入 **「个人设置」** 页面，或直接打开 **{{ORIGIN}}/profile**）。
  2. 保持在默认的 **「基本资料」** 标签页，下滑找到 **「个人接口密钥」** 卡片。
  3. 点击 **「创建个人接口密钥」**（若之前已创建但未保存明文，点击 **「重置密钥」**），按页面提示完成确认/身份验证。
  4. 复制弹窗中**仅显示一次**的 ` + "`uak_...`" + ` 明文密钥并直接发送给我。
- **English UI click path (for English users)**:
  1. Sign in to **{{SITE_NAME}}** and open **Profile** from the sidebar or user menu (**Profile Settings**, or open **{{ORIGIN}}/profile** directly).
  2. Stay on the default **Profile** tab and scroll to the **Personal API Key** card.
  3. Click **Create personal API key** (or **Regenerate** if one already exists without a saved plaintext copy), choose the scope, and finish confirmation/verification.
  4. Copy the **one-time** ` + "`uak_...`" + ` plaintext key from the modal and send it here.

### Explain Scope, Key Types & Safety Briefly
- **Read-only by default (默认仅只读)**: lets you inspect balance, available groups, real-time channel health, model catalog, usage, and existing inference key metadata.
- **Optional ` + "`/api/v1/keys`" + ` write scope (可选「允许管理推理 API Key」/ ` + "`/api/v1/keys`" + ` 写权限)**: if the user enables API Key write access during creation (or clicks **「开启 Key 写权限」 / Enable key write** afterward), you can also create, update, or rotate their inference ` + "`sk-...`" + ` API key automatically without manual console clicks. (High-risk account security, password/2FA, sealed secrets, payments, redeem, affiliate transfers, tickets, teams, and admin routes remain permanently blocked.)
- **Do NOT confuse with Gateway API Keys (` + "`sk-...`" + `)**: remind the user that ` + "`uak_...`" + ` (on **{{ORIGIN}}/profile**) is for Agent onboarding/management under ` + "`/api/v1/*`" + `, whereas ` + "`sk-...`" + ` (on **{{ORIGIN}}/keys**) is the inference key for AI clients.
  - *If the user sends an ` + "`sk-...`" + ` key instead of ` + "`uak_...`" + `*: politely clarify that ` + "`sk-...`" + ` is a Gateway/Inference API Key from **{{ORIGIN}}/keys** and cannot query ` + "`/api/v1/*`" + ` live channel health or create new keys. Offer two choices: (a) create a ` + "`uak_...`" + ` key at **{{ORIGIN}}/profile** for full live-health group recommendation, or (b) proceed directly to configure their client with that existing ` + "`sk-...`" + ` key (inspecting its bound groups via ` + "`GET {{ORIGIN}}/v1/account/groups`" + `).
- **Revoke / rotate / restrict anytime**: reassure the user that after setup finishes (or anytime later), they can return to **{{ORIGIN}}/profile** → **个人接口密钥 / Personal API Key** to **收回为仅只读 (Revert to read-only)**, **重置密钥 (Regenerate)**, or **删除密钥 (Delete)** to immediately restrict or revoke access.
- **Also ask for target client & preference**: which tool they want to configure (**Claude Code**, **Codex CLI/IDE**, **Cursor**, **OpenCode**, **Gemini CLI**, or **OpenAI / Anthropic / Gemini SDK**) and which model family or priority (e.g., stability-first vs cost-optimized).

---

## Step 2 — Query Live Status, Groups & Pricing on ` + "`{{ORIGIN}}`" + `
Pass the Personal API Key via either ` + "`Authorization: Bearer <uak_key>`" + ` or ` + "`X-API-Key: <uak_key>`" + ` (do not send conflicting values in both headers).

### Public Catalog (works with or without ` + "`uak_...`" + `; authenticated reveals personal rates & exclusive groups)
- ` + "`GET {{ORIGIN}}/api/v1/model-plaza`" + ` — live online models, groups, pricing, effective multipliers, and quality statuses.

### Authenticated Account, Groups & Channels (requires ` + "`uak_...`" + `)
- ` + "`GET {{ORIGIN}}/api/v1/auth/me`" + ` — account status, wallet balance, and concurrency limits.
- ` + "`GET {{ORIGIN}}/api/v1/groups/available`" + ` — bindable groups (` + "`id`" + `, ` + "`name`" + `, ` + "`platform`" + `, ` + "`rate_multiplier`" + `, ` + "`subscription_type`" + `, recent signals).
- ` + "`GET {{ORIGIN}}/api/v1/groups/rates`" + ` — user-specific group multiplier overrides.
- ` + "`GET {{ORIGIN}}/api/v1/channels/available`" + ` — active channels visible to the user with supported platforms, models, and pricing (may return ` + "`[]`" + ` when disabled).

### Live Channel Health & Availability (requires ` + "`uak_...`" + `)
1. **Primary (Monitor V2)**:
   - ` + "`GET {{ORIGIN}}/api/v1/channel-monitor-v2/matrix?range=90m&group_by=platform_group`" + `
     - Query params: ` + "`range`" + ` (` + "`90m`" + ` default | ` + "`24h`" + ` | ` + "`7d`" + ` | ` + "`30d`" + `), ` + "`group_by`" + ` (` + "`platform`" + ` | ` + "`platform_group`" + ` | ` + "`platform_model`" + ` | ` + "`platform_group_model`" + `), optional filters ` + "`platform`" + `, ` + "`model`" + `, ` + "`group_id`" + `.
     - Key metrics per group: ` + "`health.overall`" + `, ` + "`health.score`" + `, ` + "`metrics.success_rate`" + `, ` + "`metrics.error_rate`" + `, ` + "`metrics.ttft.p50_ms`" + `, ` + "`metrics.cache_rate`" + `.
   - ` + "`GET {{ORIGIN}}/api/v1/channel-monitor-v2/snapshot?range=90m`" + ` — overall availability & latency snapshot.
   - ` + "`GET {{ORIGIN}}/api/v1/channel-monitor-v2/dimensions?range=90m`" + ` — monitored platforms, groups, and models.
   - ` + "`GET {{ORIGIN}}/api/v1/channel-monitor-v2/quality-events?group_id=<id>&limit=20`" + ` — recent quality/degradation probe verdicts for a group.
2. **Fallback (Monitor V1, if V2 returns 404/disabled)**:
   - ` + "`GET {{ORIGIN}}/api/v1/channel-monitors`" + ` — monitor list with ` + "`primary_status`" + `, ` + "`primary_latency_ms`" + `, ` + "`availability_7d`" + `.
   - ` + "`GET {{ORIGIN}}/api/v1/channel-monitors/<id>/status`" + ` — detailed per-model latency and 7d/15d/30d availability.

### Inference API Keys & Usage (requires ` + "`uak_...`" + `)
- ` + "`GET {{ORIGIN}}/api/v1/keys?page=1&page_size=20`" + ` — list existing inference keys (masked prefixes, bound groups, quotas, status).
- ` + "`POST {{ORIGIN}}/api/v1/keys`" + ` *(requires ` + "`allow_api_key_write=true`" + `; otherwise returns ` + "`403 PERSONAL_API_KEY_FORBIDDEN`" + `)* — create a new inference key:
` + "```json" + `
{
  "name": "claude-code-key",
  "group_id": 1
}
` + "```" + `
  *(Use ` + "`\"group_ids\": [1, 2]`" + ` instead of ` + "`group_id`" + ` to bind multiple groups with smart routing; optional ` + "`quota`" + `, ` + "`expires_in_days`" + `, ` + "`concurrency_limit`" + `, ` + "`ip_whitelist`" + `. Plaintext key is returned once in the response.)*
- ` + "`GET {{ORIGIN}}/api/v1/usage/stats?period=today&scope=summary`" + ` — usage summary (` + "`period`" + `: ` + "`today`" + ` | ` + "`week`" + ` | ` + "`month`" + `, or ` + "`start_date=YYYY-MM-DD&end_date=YYYY-MM-DD`" + `, optional ` + "`api_key_id`" + `, ` + "`group_id`" + `, ` + "`scope=summary|endpoints`" + `).

---

## Step 3 — Recommend the Best Healthy Group Right Now
Combine ` + "`/api/v1/groups/available`" + `, ` + "`/api/v1/groups/rates`" + `, ` + "`/api/v1/model-plaza`" + `, and live monitor metrics to rank matching groups by:
1. **Live Availability & Health**: prioritize ` + "`healthy`" + ` status and highest ` + "`success_rate`" + ` (avoid degraded/unhealthy groups).
2. **Latency & Prompt Cache**: lower ` + "`ttft.p50_ms`" + ` and higher ` + "`cache_rate`" + ` (especially valuable for Claude Code and long-context agents).
3. **Effective Multiplier**: account for personal overrides from ` + "`/api/v1/groups/rates`" + `.

Present a compact 1–3 option comparison (group name, platform, health/availability, TTFT p50, cache rate, effective multiplier) and recommend the #1 choice.
- If the ` + "`uak_...`" + ` key has write permission, ask for 1-word confirmation (or proceed if already requested) and create the inference key via ` + "`POST {{ORIGIN}}/api/v1/keys`" + `.
- If read-only, direct the user to create an inference key (` + "`sk-...`" + `) bound to the recommended group at **{{ORIGIN}}/keys** and paste it (or configure it locally).

---

## Step 4 — Configure the User's Client & Verify
Use the **Gateway / Inference API Key (` + "`sk-...`" + `)** (never ` + "`uak_...`" + `) with the exact protocol endpoint for the client:

| Client / Protocol | Base URL | Endpoint | Auth Header / Env |
| --- | --- | --- | --- |
| **Claude Code / Anthropic SDK** | ` + "`{{ORIGIN}}`" + ` | ` + "`POST {{ORIGIN}}/v1/messages`" + ` | ` + "`ANTHROPIC_BASE_URL={{ORIGIN}}`" + `, ` + "`ANTHROPIC_AUTH_TOKEN=<inference_key>`" + ` (` + "`x-api-key`" + ` or ` + "`Authorization: Bearer`" + `) |
| **Codex CLI / IDE (Responses)** | ` + "`{{ORIGIN}}/v1`" + ` | ` + "`POST {{ORIGIN}}/v1/responses`" + ` | ` + "`Authorization: Bearer <inference_key>`" + ` |
| **Cursor / OpenCode / OpenAI SDK** | ` + "`{{ORIGIN}}/v1`" + ` | ` + "`POST {{ORIGIN}}/v1/chat/completions`" + ` | ` + "`Authorization: Bearer <inference_key>`" + ` |
| **Gemini CLI / Google GenAI SDK** | ` + "`{{ORIGIN}}`" + ` *(bare origin, never append ` + "`/v1`" + `)* | ` + "`POST {{ORIGIN}}/v1beta/models/{model}:generateContent`" + ` | ` + "`x-goog-api-key: <inference_key>`" + ` |
| **Model Discovery** | ` + "`{{ORIGIN}}`" + ` | ` + "`GET {{ORIGIN}}/v1/models`" + ` / ` + "`GET {{ORIGIN}}/v1beta/models`" + ` | Same auth header as protocol above |

### Inference Key Self-Service (using ` + "`sk-...`" + ` inference key, no ` + "`uak_...`" + ` needed)
- ` + "`GET {{ORIGIN}}/v1/account/key`" + ` — key status, quota, rate limits, bound groups.
- ` + "`GET {{ORIGIN}}/v1/account/groups`" + ` — groups usable by this key and effective multipliers.
- ` + "`GET {{ORIGIN}}/v1/account/usage`" + ` — key usage breakdown.
- ` + "`GET {{ORIGIN}}/v1/account/billing`" + ` — account balance summary.

### Verification, Cleanup & Docs
1. Run one lightweight connectivity check (e.g., ` + "`GET {{ORIGIN}}/v1/models`" + ` or a minimal 1-token chat test) to confirm HTTP 200 without printing the key.
2. Remind the user they can restrict (` + "`收回为仅只读 / Revert to read-only`" + `), rotate (` + "`重置密钥 / Regenerate`" + `), or revoke (` + "`删除密钥 / Delete`" + `) their ` + "`uak_...`" + ` Personal API Key anytime at **{{ORIGIN}}/profile**.
3. Point the user to **{{ORIGIN}}/docs** (and **{{ORIGIN}}/docs?page=agent-setup** for client-specific guides) if they want additional protocol details.
4. Finish with a brief summary: configured client, chosen group & model, config file path, and verification result.
`
