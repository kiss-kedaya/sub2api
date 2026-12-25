//go:build embed

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	htmlpkg "html"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	seoDefaultSiteName = "AI API Gateway"
	seoIndexNowEnvKey  = "SEO_INDEXNOW_KEY"
)

type seoSiteMeta struct {
	SiteName         string
	SiteSubtitle     string
	SiteLogo         string
	ConfiguredOrigin string
	IsSubsite        bool
}

type routeSEO struct {
	Title          string
	Description    string
	Heading        string
	BodyParagraphs []string
	CanonicalPath  string
	Indexable      bool
	SchemaType     string // "WebSite", "TechArticle", "WebPage"
}

type seoDocEntry struct {
	ID          string
	Title       string
	Description string
	Summary     string
}

type seoLegalEntry struct {
	ID          string
	Title       string
	Description string
	Summary     string
}

var seoDocCatalog = []seoDocEntry{
	{
		ID:          "quick-start",
		Title:       "快速开始与首次调用 API",
		Description: "了解如何创建 API 密钥、选择在线模型并通过 OpenAI、Anthropic 或 Gemini 兼容协议完成首次 API 请求与流式调用。",
		Summary:     "本指南演示如何配置 API 端点、鉴权请求头与模型标识，并兼容主流 SDK、编程 Agent 与桌面及移动端客户端快速接入。",
	},
	{
		ID:          "authentication",
		Title:       "密钥与鉴权配置",
		Description: "详解 API 密钥的 Bearer、x-api-key 与 x-goog-api-key 鉴权方式、智能路由与分组绑定权限以及安全使用规范。",
		Summary:     "同一个站点 API 密钥可用于模型对话与可用工具接口，支持按协议自动识别鉴权头并在控制台随时管理配额与访问策略。",
	},
	{
		ID:          "models",
		Title:       "模型列表与价格倍率",
		Description: "通过 /v1/models 与 /v1beta/models 查询当前密钥实时可用模型清单、协议支持与按分组计费的倍率说明。",
		Summary:     "建议调用标准模型列表接口获取精确模型 ID，或访问模型广场按平台与分组浏览实时在线模型、上下文窗口与折后倍率。",
	},
	{
		ID:          "streaming",
		Title:       "流式 SSE 输出与错误处理",
		Description: "说明流式 SSE 事件解析、首字超时与断流重试策略，以及常见 400、401、403、429 与 5xx 错误码的排查方法。",
		Summary:     "流式输出逐帧返回增量内容，客户端应持续读取至协议终止事件并根据标准错误信封决定是否执行退避重试。",
	},
	{
		ID:          "tools",
		Title:       "工具调用与托管网页工具",
		Description: "介绍函数调用（Function Calling / Tool Use）规范以及平台托管的网页搜索、网页抓取工具在多协议下的接入用法。",
		Summary:     "清晰区分客户端本地执行的函数工具与平台服务端执行的搜索、抓取工具，并说明多轮工具回传与上下文缓存注意事项。",
	},
	{
		ID:          "image-generation",
		Title:       "图像生成与编辑接口",
		Description: "使用统一图像生成、图生图编辑与尺寸质量参数接口调用多款主流生图模型，支持同步返回与高分辨率输出。",
		Summary:     "覆盖文生图、多图参考编辑与输出格式配置，帮助开发者通过标准 HTTP 请求在业务中快速集成稳定高质量的图像生成能力。",
	},
	{
		ID:          "nano-banana",
		Title:       "Nano Banana 图像模型指南",
		Description: "详解 Nano Banana 图像模型的提示词技巧、分辨率与宽高比参数、多图参考输入及原生协议调用示例。",
		Summary:     "提供原生调用请求体结构与多轮图像编辑示例，说明支持的宽高比、分辨率档位与输出解码方式。",
	},
	{
		ID:          "video-generation",
		Title:       "视频生成异步任务接口",
		Description: "通过 /v1/videos 创建、轮询并下载 AI 视频生成任务，支持文生视频、图生视频参考及视频编辑扩展工作流。",
		Summary:     "采用创建任务、轮询状态与下载成片的异步流程，兼容多款主流视频生成模型并支持时长、分辨率与镜头编辑参数。",
	},
	{
		ID:          "agent-setup",
		Title:       "客户端与编程 Agent 配置指南",
		Description: "一站式配置 Claude Code、Codex、Gemini CLI、Cursor、OpenCode 与移动端 Chatbox、RikkaHub 等主流 AI 客户端。",
		Summary:     "汇总桌面编程 Agent 与手机端聊天应用的 Base URL、环境变量配置、一键导入流程与常见连接排查清单。",
	},
	{
		ID:          "codex",
		Title:       "接入 Codex CLI 与 IDE",
		Description: "使用 OpenAI Responses 协议快速配置 Codex CLI 与插件，包含 base_url、API 密钥与推理档位参数说明。",
		Summary:     "按步骤配置 Codex 的端点与密钥环境变量，确保模型名称与所绑分组权限匹配并开启稳定的流式响应连接。",
	},
	{
		ID:          "claude-code",
		Title:       "接入 Claude Code 开发指南",
		Description: "使用 Anthropic Messages 原生入口与环境变量将 Claude Code 接入 API 网关，支持长上下文与提示词缓存命中。",
		Summary:     "说明 ANTHROPIC_BASE_URL 与 ANTHROPIC_AUTH_TOKEN 配置方法、推荐模型选择以及保持高缓存命中率的最佳实践。",
	},
	{
		ID:          "gemini-cli",
		Title:       "接入 Gemini CLI 配置说明",
		Description: "通过原生 Gemini /v1beta 入口配置 Gemini CLI 与官方 SDK，正确填写裸域名端点并指定在线模型 ID。",
		Summary:     "详细介绍 Gemini CLI 的鉴权请求头与端点格式差异，避免误拼 /v1 前缀导致的 404 或协议不兼容问题。",
	},
	{
		ID:          "key-self-service",
		Title:       "密钥自助查询接口",
		Description: "使用 API 密钥直接查询自身余额、订阅额度、限额消耗与绑定的可用分组信息，便于客户端与脚本实时展示用量。",
		Summary:     "无需登录控制台即可通过密钥自助接口读取账户状态与剩余额度，适合集成到桌面端状态栏与自动化监控脚本。",
	},
	{
		ID:          "manage-keys",
		Title:       "管理 API 密钥控制台接口",
		Description: "通过个人 API 密钥或控制台接口以编程方式创建、查询、更新与吊销业务 API 密钥及分组配额。",
		Summary:     "覆盖密钥生命周期管理接口的鉴权方式、请求字段与权限边界，方便团队自动化分发与轮换调用凭证。",
	},
	{
		ID:          "chat-completions",
		Title:       "Chat Completions 接口参考",
		Description: "POST /v1/chat/completions 完整接口参考：消息结构、流式 SSE、工具调用、多模态输入与结构化输出示例。",
		Summary:     "兼容标准 OpenAI Chat Completions 协议，覆盖请求参数、响应字段、usage 用量统计与多语言 SDK 调用示例。",
	},
	{
		ID:          "responses",
		Title:       "OpenAI Responses 接口参考",
		Description: "POST /v1/responses 完整接口参考：支持推理参数、上下文续接、流式事件、内置工具调用与多模态内容。",
		Summary:     "兼容新版 Responses API 与流式状态事件模型，适用于 Codex 与新一代多步 Agent 工作流的高效接入。",
	},
	{
		ID:          "messages",
		Title:       "Anthropic Messages 接口参考",
		Description: "POST /v1/messages 完整接口参考：系统提示词、Prompt Cache 缓存断点、Thinking 思考块与工具调用规范。",
		Summary:     "原样兼容 Anthropic Messages 协议与 beta 特性头，支持流式事件、缓存写入/读取计量与长上下文调用。",
	},
	{
		ID:          "gemini",
		Title:       "Gemini 原生接口参考",
		Description: "POST /v1beta/models/{model}:generateContent 原生接口参考：多模态 parts、函数声明、流式传输与搜索增强。",
		Summary:     "提供 Gemini 原生 generateContent 与 streamGenerateContent 路径说明、鉴权请求头与响应结构解析。",
	},
	{
		ID:          "deepseek-search",
		Title:       "网页与图片搜索 Search 工具接口",
		Description: "POST /v1/tools/search 独立网页与图片搜索接口文档：支持文本检索、文搜图与以图搜图，最长 10,000 字符查询与 48 MiB 请求体。",
		Summary:     "无需构造完整对话消息即可直接调用联网文本与图片搜索工具（text / text_to_image / image_to_image），返回结构化图文结果与临时图片链接。",
	},
	{
		ID:          "deepseek-fetch",
		Title:       "网页抓取 Fetch 工具接口",
		Description: "POST /v1/tools/fetch 独立网页正文抓取接口文档：传入目标 URL 即可直接提取清洗后的可读网页内容。",
		Summary:     "采用与 Search 一致的鉴权方式，直接将网页链接转为结构化文本正文，减少模型侧冗余工具调用轮次。",
	},
	{
		ID:          "deepseek-asr",
		Title:       "语音识别 ASR 工具接口",
		Description: "POST /v1/tools/asr 独立语音转文字接口文档：通过 multipart/form-data 上传音频文件并返回高精度识别文本。",
		Summary:     "支持常见音频格式文件直接上传转写，无需额外指定对话模型字段，适用于语音笔记与音视频字幕处理流程。",
	},
	{
		ID:          "deepseek-tts",
		Title:       "语音合成 TTS 工具接口",
		Description: "POST /v1/tools/tts 独立文本转语音接口文档：提交文本、音色与输出格式参数，直接获取高质量合成音频流。",
		Summary:     "支持自定义音色、音频封装格式与 Markdown 清洗选项，通过单次 HTTP 请求返回可直接播放或落盘的语音数据。",
	},
	{
		ID:          "deepseek-ocr",
		Title:       "文档识别 OCR 工具接口",
		Description: "POST /v1/tools/ocr 独立文档与图片文字识别接口文档：上传图片或文档文件提取高精度结构化文本内容。",
		Summary:     "使用标准文件上传表单即可完成扫描件、截图与复杂排版文档的文字提取，便于后续检索与知识库入库。",
	},
}

var seoDocByID = func() map[string]seoDocEntry {
	m := make(map[string]seoDocEntry, len(seoDocCatalog))
	for _, item := range seoDocCatalog {
		m[item.ID] = item
	}
	return m
}()

var seoLegalCatalog = []seoLegalEntry{
	{
		ID:          "privacy",
		Title:       "隐私政策",
		Description: "查阅账户信息收集范围、API 请求日志保留策略、安全防护措施及用户数据权利的完整隐私政策说明。",
		Summary:     "本隐私政策阐明平台在提供 API 网关与控制台服务过程中如何收集、使用、保护与留存必要的账户及运维数据。",
	},
	{
		ID:          "terms",
		Title:       "服务条款",
		Description: "查阅账户使用规范、计费与余额结算规则、服务可用性说明及双方权责界定的完整服务条款协议。",
		Summary:     "本服务条款规定使用网站、控制台与 API 接口服务时需遵守的合规义务、计费标准及服务变更与终止规则。",
	},
	{
		ID:          "aup",
		Title:       "可接受使用政策",
		Description: "查阅平台禁止滥用行为、安全合规红线、内容安全要求及违规处置机制的可接受使用政策（AUP）。",
		Summary:     "明确禁止违法违规、恶意攻击、绕过风控与滥用模型资源等行为，保障全体正常开发者的服务稳定性与合规性。",
	},
	{
		ID:          "disclaimer",
		Title:       "免责条款与特定服务说明",
		Description: "查阅 AI 模型输出准确性声明、第三方上游可用性边界及开发者业务集成风险提示的免责条款。",
		Summary:     "说明生成式 AI 输出的局限性与第三方上游服务波动风险，提醒开发者在关键业务场景做好人工复核与容灾设计。",
	},
	{
		ID:          "refund",
		Title:       "退款政策",
		Description: "查阅账户余额充值、订阅周期、按量消耗计费及异常订单申诉与退款受理条件的完整退款政策说明。",
		Summary:     "详细列出按实际 Token 消耗计费的结算规则、符合退款条件的申诉路径及工单审核处理时效。",
	},
	{
		ID:          "dpa",
		Title:       "数据处理协议",
		Description: "查阅企业与开发者使用 API 网关处理业务数据时的控制者/处理者角色、安全措施与跨境传输说明（DPA）。",
		Summary:     "针对企业合规与团队接入需求，明确请求传输加密、访问控制与日志留存最小化原则。",
	},
	{
		ID:          "compliance",
		Title:       "合规与安全说明",
		Description: "了解平台在传输加密、密钥隔离、审计日志与安全响应方面的核心合规控制与工程安全实践。",
		Summary:     "概述站点在账号安全、双因素认证、接口鉴权与异常流量防护方面的架构保障措施。",
	},
	{
		ID:          "supported-regions",
		Title:       "支持国家和地区",
		Description: "查阅平台及上游模型服务适用的支持国家与地区范围、区域合规限制及跨境接入注意事项说明。",
		Summary:     "列出受支持的服务区域与上游合规限制提示，帮助开发者在部署全球业务前确认区域可用性。",
	},
}

var seoLegalByID = func() map[string]seoLegalEntry {
	m := make(map[string]seoLegalEntry, len(seoLegalCatalog))
	for _, item := range seoLegalCatalog {
		m[item.ID] = item
	}
	return m
}()

var seoLegalAliases = map[string]string{
	"privacy-policy":                  "privacy",
	"terms-of-service":                "terms",
	"usage-policy":                    "aup",
	"acceptable-use":                  "aup",
	"acceptable-use-policy":           "aup",
	"service-specific-terms":          "disclaimer",
	"refund-policy":                   "refund",
	"supported-countries":             "supported-regions",
	"supported-countries-and-regions": "supported-regions",
}

func extractSEOSiteMeta(settingsJSON []byte) seoSiteMeta {
	meta := seoSiteMeta{
		SiteName: seoDefaultSiteName,
	}
	if len(settingsJSON) == 0 {
		return meta
	}

	var cfg struct {
		SiteName          string `json:"site_name"`
		SiteSubtitle      string `json:"site_subtitle"`
		SiteLogo          string `json:"site_logo"`
		APIBaseURL        string `json:"api_base_url"`
		FrontendURL       string `json:"frontend_url"`
		DocURL            string `json:"doc_url"`
		OAuthBrokerOrigin string `json:"oauth_broker_origin"`
		TenantIsolated    bool   `json:"tenant_isolated"`
		SubsiteID         *int64 `json:"subsite_id"`
		SubsiteDomain     string `json:"subsite_domain"`
	}
	if err := json.Unmarshal(settingsJSON, &cfg); err != nil {
		return meta
	}

	isSubsite := cfg.TenantIsolated || (cfg.SubsiteID != nil && *cfg.SubsiteID > 0) || strings.TrimSpace(cfg.SubsiteDomain) != ""
	siteName := strings.TrimSpace(cfg.SiteName)
	if isSubsite && (siteName == "" || strings.EqualFold(siteName, "Sub2API")) {
		siteName = strings.TrimSpace(cfg.SubsiteDomain)
	}
	if siteName == "" {
		siteName = seoDefaultSiteName
	}

	meta.SiteName = siteName
	meta.SiteSubtitle = strings.TrimSpace(cfg.SiteSubtitle)
	rawLogo := strings.TrimSpace(cfg.SiteLogo)
	if isSubsite {
		rawLogo = service.SanitizeSubsiteLogoURL(rawLogo, cfg.OAuthBrokerOrigin)
	}
	lowerLogo := strings.ToLower(rawLogo)
	switch {
	case strings.HasPrefix(lowerLogo, "data:image/svg+xml"):
		meta.SiteLogo = ""
	case strings.HasPrefix(lowerLogo, "data:image/"):
		meta.SiteLogo = "/site-logo"
	default:
		meta.SiteLogo = safeImageURL(rawLogo)
	}
	meta.IsSubsite = isSubsite

	if isSubsite {
		if domain := sanitizeHostForCanonical(cfg.SubsiteDomain); domain != "" {
			meta.ConfiguredOrigin = "https://" + domain
		} else if origin := extractOriginURL(cfg.APIBaseURL); origin != "" {
			meta.ConfiguredOrigin = origin
		}
	} else {
		if origin := extractOriginURL(cfg.APIBaseURL); origin != "" {
			meta.ConfiguredOrigin = origin
		} else if origin := extractOriginURL(cfg.FrontendURL); origin != "" {
			meta.ConfiguredOrigin = origin
		}
	}

	return meta
}

func extractOriginURL(raw string) string {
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
	host := sanitizeHostForCanonical(u.Host)
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func sanitizeHostForCanonical(rawHost string) string {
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

func resolveCanonicalOriginWithSource(c *gin.Context, site seoSiteMeta) (origin string, configured bool) {
	if c != nil && c.Request != nil {
		if tenant, ok := activeSubsiteTenant(c.Request.Context()); ok {
			if domain := sanitizeHostForCanonical(tenant.Domain); domain != "" {
				return "https://" + domain, true
			}
		}
	}
	if site.ConfiguredOrigin != "" {
		return site.ConfiguredOrigin, true
	}
	if c == nil || c.Request == nil {
		return "", false
	}
	host := sanitizeHostForCanonical(c.Request.Host)
	if host == "" {
		return "", false
	}
	scheme := "http"
	if ip.IsContextHTTPS(c) {
		scheme = "https"
	}
	return scheme + "://" + host, false
}

func resolveCanonicalOrigin(c *gin.Context, site seoSiteMeta) string {
	origin, _ := resolveCanonicalOriginWithSource(c, site)
	return origin
}

func resolveRouteSEO(path string, query url.Values, site seoSiteMeta) routeSEO {
	siteName := strings.TrimSpace(site.SiteName)
	if siteName == "" {
		siteName = seoDefaultSiteName
	}

	normalized := strings.TrimSpace(path)
	if normalized == "" {
		normalized = "/"
	}
	if len(normalized) > 1 {
		normalized = strings.TrimRight(normalized, "/")
	}

	switch {
	case normalized == "/" || normalized == "/home":
		desc := fmt.Sprintf("%s 提供多模型统一 AI API 网关服务，原生兼容 OpenAI Chat/Responses、Anthropic Messages 与 Gemini 协议，配备完整开发文档、模型广场与透明 Token 计费。", siteName)
		if sub := strings.TrimSpace(site.SiteSubtitle); sub != "" && len([]rune(sub)) >= 24 && len([]rune(sub)) <= 90 {
			desc = fmt.Sprintf("%s（%s）——多模型统一 AI API 网关，兼容 OpenAI、Anthropic 与 Gemini 协议，支持高速流式输出、模型广场比价与开发者文档一站式接入。", siteName, sub)
		}
		homeTitle := seoDefaultSiteName
		if !strings.EqualFold(siteName, seoDefaultSiteName) {
			homeTitle = fmt.Sprintf("%s - %s", siteName, seoDefaultSiteName)
		}
		return routeSEO{
			Title:       homeTitle,
			Description: desc,
			Heading:     siteName,
			BodyParagraphs: []string{
				desc,
				"开发者可通过单一 API 密钥接入多款主流大语言模型、图像生成与视频生成接口，支持 Claude Code、Codex、Gemini CLI 及常见桌面与移动端 AI 客户端一键配置，并提供实时用量明细与分组倍率透明展示。",
			},
			CanonicalPath: "/",
			Indexable:     true,
			SchemaType:    "WebSite",
		}

	case normalized == "/model-plaza":
		desc := fmt.Sprintf("浏览 %s 模型广场：按平台与分组实时查看在线大语言模型、多模态与工具模型清单、上下文窗口及折后计费倍率，一键复制精确模型 ID。", siteName)
		return routeSEO{
			Title:       fmt.Sprintf("模型广场与实时倍率 - %s", siteName),
			Description: desc,
			Heading:     "模型广场",
			BodyParagraphs: []string{
				desc,
				"支持按 OpenAI、Anthropic、Gemini 等协议平台、分组与价格倍率快速筛选模型，帮助开发者与团队在接入前准确核对模型可用性与成本结构。",
			},
			CanonicalPath: "/model-plaza",
			Indexable:     true,
			SchemaType:    "WebPage",
		}

	case normalized == "/key-usage":
		desc := fmt.Sprintf("使用 %s 密钥用量查询工具：无需登录控制台即可自助查询 API 密钥剩余额度、已消耗 Token、绑定分组与有效状态。", siteName)
		return routeSEO{
			Title:       fmt.Sprintf("API 密钥用量查询 - %s", siteName),
			Description: desc,
			Heading:     "API 密钥用量查询",
			BodyParagraphs: []string{
				desc,
				"输入您的 API 密钥即可实时核对余额、限额进度与请求统计，便于团队成员或客户端用户随时掌握消耗情况。",
			},
			CanonicalPath: "/key-usage",
			Indexable:     true,
			SchemaType:    "WebPage",
		}

	case normalized == "/docs":
		pageID := ""
		if query != nil {
			pageID = strings.TrimSpace(query.Get("page"))
		}
		if pageID == "" || pageID == "quick-start" {
			doc := seoDocByID["quick-start"]
			desc := fmt.Sprintf("%s API 开发文档：%s", siteName, doc.Description)
			return routeSEO{
				Title:          fmt.Sprintf("API 开发文档与快速开始 - %s", siteName),
				Description:    desc,
				Heading:        doc.Title,
				BodyParagraphs: []string{desc, doc.Summary},
				CanonicalPath:  "/docs",
				Indexable:      true,
				SchemaType:     "TechArticle",
			}
		}
		if doc, ok := seoDocByID[pageID]; ok {
			desc := fmt.Sprintf("%s 开发文档 · %s：%s", siteName, doc.Title, doc.Description)
			return routeSEO{
				Title:          fmt.Sprintf("%s · API 文档 - %s", doc.Title, siteName),
				Description:    desc,
				Heading:        doc.Title,
				BodyParagraphs: []string{desc, doc.Summary},
				CanonicalPath:  "/docs?page=" + url.QueryEscape(doc.ID),
				Indexable:      true,
				SchemaType:     "TechArticle",
			}
		}
		return routeSEO{
			Title:         fmt.Sprintf("API 文档 - %s", siteName),
			Description:   fmt.Sprintf("%s API 开发文档与协议参考中心，涵盖 OpenAI、Anthropic、Gemini 与多款编程 Agent 接入教程。", siteName),
			Heading:       "API 文档",
			CanonicalPath: "/docs",
			Indexable:     false,
			SchemaType:    "TechArticle",
		}

	case normalized == "/agent-setup" || strings.HasPrefix(normalized, "/agent-setup/"):
		doc := seoDocByID["agent-setup"]
		desc := fmt.Sprintf("%s %s：%s", siteName, doc.Title, doc.Description)
		return routeSEO{
			Title:          fmt.Sprintf("%s - %s", doc.Title, siteName),
			Description:    desc,
			Heading:        doc.Title,
			BodyParagraphs: []string{desc, doc.Summary},
			CanonicalPath:  "/docs?page=agent-setup",
			Indexable:      true,
			SchemaType:     "TechArticle",
		}

	case normalized == "/legal":
		entry := seoLegalByID["privacy"]
		desc := fmt.Sprintf("%s %s：%s", siteName, entry.Title, entry.Description)
		return routeSEO{
			Title:          fmt.Sprintf("%s - %s", entry.Title, siteName),
			Description:    desc,
			Heading:        entry.Title,
			BodyParagraphs: []string{desc, entry.Summary},
			CanonicalPath:  "/legal/privacy",
			Indexable:      true,
			SchemaType:     "WebPage",
		}

	case strings.HasPrefix(normalized, "/legal/"):
		rawID := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(normalized, "/legal/")))
		if canonicalID, ok := seoLegalAliases[rawID]; ok {
			rawID = canonicalID
		}
		if entry, ok := seoLegalByID[rawID]; ok {
			desc := fmt.Sprintf("%s %s：%s", siteName, entry.Title, entry.Description)
			return routeSEO{
				Title:          fmt.Sprintf("%s - %s", entry.Title, siteName),
				Description:    desc,
				Heading:        entry.Title,
				BodyParagraphs: []string{desc, entry.Summary},
				CanonicalPath:  "/legal/" + entry.ID,
				Indexable:      true,
				SchemaType:     "WebPage",
			}
		}
		return routeSEO{
			Title:       fmt.Sprintf("法律与合规文档 - %s", siteName),
			Description: fmt.Sprintf("查看 %s 的法律协议、隐私政策与合规说明文档。", siteName),
			Heading:     "法律与合规文档",
			Indexable:   false,
		}

	case normalized == "/login":
		return routeSEO{
			Title:       fmt.Sprintf("登录控制台 - %s", siteName),
			Description: fmt.Sprintf("登录 %s 控制台管理您的 API 密钥、账户余额、模型权限与实时调用记录。", siteName),
			Heading:     "登录控制台",
			Indexable:   false,
		}

	case normalized == "/register":
		return routeSEO{
			Title:       fmt.Sprintf("注册账户 - %s", siteName),
			Description: fmt.Sprintf("注册 %s 开发者账户，快速创建 API 密钥并接入多模型 AI 接口网关。", siteName),
			Heading:     "注册账户",
			Indexable:   false,
		}

	case normalized == "/forgot-password" || normalized == "/reset-password" || normalized == "/email-verify":
		return routeSEO{
			Title:       fmt.Sprintf("账户安全验证 - %s", siteName),
			Description: fmt.Sprintf("%s 账户密码找回、邮箱验证与安全凭证管理页面。", siteName),
			Heading:     "账户安全验证",
			Indexable:   false,
		}

	default:
		return routeSEO{
			Title:       fmt.Sprintf("控制台 - %s", siteName),
			Description: fmt.Sprintf("%s 开发者控制台与多模型 AI API 网关管理界面。", siteName),
			Heading:     siteName,
			Indexable:   false,
		}
	}
}

func applyRouteSEO(html []byte, spec routeSEO, site seoSiteMeta, canonicalOrigin, nonce string) []byte {
	// 1. Replace <title>...</title> with the route-specific title.
	result := replaceHTMLTitle(html, spec.Title)

	// 2. Strip any static fallback <meta name="description" ...> so each page emits exactly one.
	result = stripStaticMetaDescription(result)

	// 3. Build per-route SEO head tags (meta description, robots, canonical, OG/Twitter, JSON-LD).
	var headTags bytes.Buffer
	_, _ = headTags.WriteString("\n    <meta name=\"description\" content=\"")
	_, _ = headTags.WriteString(htmlpkg.EscapeString(spec.Description))
	_, _ = headTags.WriteString("\" />")

	robotsVal := "noindex, nofollow"
	if spec.Indexable {
		robotsVal = "index, follow"
	}
	_, _ = headTags.WriteString("\n    <meta name=\"robots\" content=\"")
	_, _ = headTags.WriteString(robotsVal)
	_, _ = headTags.WriteString("\" />")

	canonicalURL := ""
	if canonicalOrigin != "" && spec.CanonicalPath != "" {
		canonicalURL = canonicalOrigin + spec.CanonicalPath
		_, _ = headTags.WriteString("\n    <link rel=\"canonical\" href=\"")
		_, _ = headTags.WriteString(htmlpkg.EscapeString(canonicalURL))
		_, _ = headTags.WriteString("\" />")
	}

	if spec.Indexable {
		ogType := "website"
		if spec.SchemaType == "TechArticle" {
			ogType = "article"
		}
		_, _ = headTags.WriteString("\n    <meta property=\"og:type\" content=\"")
		_, _ = headTags.WriteString(ogType)
		_, _ = headTags.WriteString("\" />")
		_, _ = headTags.WriteString("\n    <meta property=\"og:site_name\" content=\"")
		_, _ = headTags.WriteString(htmlpkg.EscapeString(site.SiteName))
		_, _ = headTags.WriteString("\" />")
		_, _ = headTags.WriteString("\n    <meta property=\"og:title\" content=\"")
		_, _ = headTags.WriteString(htmlpkg.EscapeString(spec.Title))
		_, _ = headTags.WriteString("\" />")
		_, _ = headTags.WriteString("\n    <meta property=\"og:description\" content=\"")
		_, _ = headTags.WriteString(htmlpkg.EscapeString(spec.Description))
		_, _ = headTags.WriteString("\" />")
		if canonicalURL != "" {
			_, _ = headTags.WriteString("\n    <meta property=\"og:url\" content=\"")
			_, _ = headTags.WriteString(htmlpkg.EscapeString(canonicalURL))
			_, _ = headTags.WriteString("\" />")
		}
		if logoURL := resolveOGImageURL(site.SiteLogo, canonicalOrigin); logoURL != "" {
			_, _ = headTags.WriteString("\n    <meta property=\"og:image\" content=\"")
			_, _ = headTags.WriteString(htmlpkg.EscapeString(logoURL))
			_, _ = headTags.WriteString("\" />")
		}
		_, _ = headTags.WriteString("\n    <meta name=\"twitter:card\" content=\"summary\" />")
		_, _ = headTags.WriteString("\n    <meta name=\"twitter:title\" content=\"")
		_, _ = headTags.WriteString(htmlpkg.EscapeString(spec.Title))
		_, _ = headTags.WriteString("\" />")
		_, _ = headTags.WriteString("\n    <meta name=\"twitter:description\" content=\"")
		_, _ = headTags.WriteString(htmlpkg.EscapeString(spec.Description))
		_, _ = headTags.WriteString("\" />")

		if ldJSON := buildStructuredDataJSON(spec, site, canonicalOrigin, canonicalURL); len(ldJSON) > 0 {
			_, _ = headTags.WriteString("\n    <script type=\"application/ld+json\" nonce=\"")
			_, _ = headTags.WriteString(NonceHTMLPlaceholder)
			_, _ = headTags.WriteString("\">")
			_, _ = headTags.Write(ldJSON)
			_, _ = headTags.WriteString("</script>")
		}
	}
	_, _ = headTags.WriteString("\n  ")

	headClose := []byte("</head>")
	if idx := bytes.Index(result, headClose); idx != -1 {
		var out bytes.Buffer
		out.Grow(len(result) + headTags.Len())
		_, _ = out.Write(result[:idx])
		_, _ = out.Write(headTags.Bytes())
		_, _ = out.Write(result[idx:])
		result = out.Bytes()
	}

	// 4. For indexable public routes, inject a semantic crawlable boot shell inside #app
	// so HTML-only crawlers & GEO indexers observe a real <h1>, substantive copy, and
	// internal links before Vue mounts (fast browsers mount before the 0.6s CSS fade-in).
	if spec.Indexable && spec.Heading != "" {
		result = injectSEOBootShell(result, spec)
	}

	return replaceNoncePlaceholder(result, nonce)
}

func replaceHTMLTitle(html []byte, title string) []byte {
	titleStart := bytes.Index(html, []byte("<title>"))
	titleEnd := bytes.Index(html, []byte("</title>"))
	if titleStart == -1 || titleEnd == -1 || titleEnd <= titleStart {
		return html
	}
	escaped := htmlpkg.EscapeString(title)
	var buf bytes.Buffer
	buf.Grow(len(html) + len(escaped))
	_, _ = buf.Write(html[:titleStart])
	_, _ = buf.WriteString("<title>")
	_, _ = buf.WriteString(escaped)
	_, _ = buf.WriteString("</title>")
	_, _ = buf.Write(html[titleEnd+len("</title>"):])
	return buf.Bytes()
}

func stripStaticMetaDescription(html []byte) []byte {
	marker := []byte(`<meta name="description"`)
	start := bytes.Index(html, marker)
	if start == -1 {
		return html
	}
	end := bytes.IndexByte(html[start:], '>')
	if end == -1 {
		return html
	}
	var buf bytes.Buffer
	buf.Grow(len(html))
	_, _ = buf.Write(html[:start])
	_, _ = buf.Write(html[start+end+1:])
	return buf.Bytes()
}

func injectSEOBootShell(html []byte, spec routeSEO) []byte {
	var shell bytes.Buffer
	_, _ = shell.WriteString(`<main class="seo-boot-shell" data-seo-shell="1"><h1>`)
	_, _ = shell.WriteString(htmlpkg.EscapeString(spec.Heading))
	_, _ = shell.WriteString(`</h1>`)
	for _, p := range spec.BodyParagraphs {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		_, _ = shell.WriteString(`<p>`)
		_, _ = shell.WriteString(htmlpkg.EscapeString(trimmed))
		_, _ = shell.WriteString(`</p>`)
	}
	_, _ = shell.WriteString(`<nav aria-label="Site navigation"><a href="/">首页</a><a href="/docs">API 文档</a><a href="/model-plaza">模型广场</a><a href="/key-usage">密钥用量查询</a><a href="/legal/terms">服务条款</a><a href="/legal/privacy">隐私政策</a></nav></main>`)

	for _, anchor := range [][]byte{
		[]byte(`<div id="app" class="isolate"></div>`),
		[]byte(`<div id="app"></div>`),
	} {
		if idx := bytes.Index(html, anchor); idx != -1 {
			openTag := anchor[:len(anchor)-len("</div>")]
			var out bytes.Buffer
			out.Grow(len(html) + shell.Len())
			_, _ = out.Write(html[:idx])
			_, _ = out.Write(openTag)
			_, _ = out.Write(shell.Bytes())
			_, _ = out.WriteString("</div>")
			_, _ = out.Write(html[idx+len(anchor):])
			return out.Bytes()
		}
	}
	return html
}

func resolveOGImageURL(siteLogo, canonicalOrigin string) string {
	trimmed := strings.TrimSpace(siteLogo)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:") {
		if canonicalOrigin != "" && !strings.HasPrefix(lower, "data:image/svg+xml") {
			return canonicalOrigin + "/site-logo"
		}
		return ""
	}
	if strings.HasPrefix(trimmed, "/") {
		if canonicalOrigin == "" {
			return ""
		}
		return canonicalOrigin + trimmed
	}
	if safe := safeImageURL(trimmed); safe != "" {
		return safe
	}
	return ""
}

func buildStructuredDataJSON(spec routeSEO, site seoSiteMeta, canonicalOrigin, canonicalURL string) []byte {
	if canonicalOrigin == "" || canonicalURL == "" {
		return nil
	}

	var payload any
	switch spec.SchemaType {
	case "WebSite":
		payload = map[string]any{
			"@context": "https://schema.org",
			"@graph": []any{
				map[string]any{
					"@type":       "WebSite",
					"name":        site.SiteName,
					"url":         canonicalOrigin + "/",
					"description": spec.Description,
					"inLanguage":  "zh-CN",
				},
				map[string]any{
					"@type":               "SoftwareApplication",
					"name":                site.SiteName,
					"applicationCategory": "DeveloperApplication",
					"operatingSystem":     "Web",
					"url":                 canonicalOrigin + "/",
					"description":         spec.Description,
				},
			},
		}
	case "TechArticle":
		payload = map[string]any{
			"@context":    "https://schema.org",
			"@type":       "TechArticle",
			"headline":    spec.Heading,
			"name":        spec.Title,
			"description": spec.Description,
			"url":         canonicalURL,
			"inLanguage":  "zh-CN",
			"publisher": map[string]any{
				"@type": "Organization",
				"name":  site.SiteName,
				"url":   canonicalOrigin + "/",
			},
		}
	default:
		payload = map[string]any{
			"@context":    "https://schema.org",
			"@type":       "WebPage",
			"name":        spec.Title,
			"description": spec.Description,
			"url":         canonicalURL,
			"inLanguage":  "zh-CN",
			"isPartOf": map[string]any{
				"@type": "WebSite",
				"name":  site.SiteName,
				"url":   canonicalOrigin + "/",
			},
		}
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return encoded
}

func buildRobotsTxt(canonicalOrigin string, isSubsite bool) []byte {
	var b strings.Builder
	_, _ = b.WriteString("User-agent: *\n")
	_, _ = b.WriteString("Allow: /\n")
	_, _ = b.WriteString("Allow: /docs\n")
	_, _ = b.WriteString("Allow: /model-plaza\n")
	_, _ = b.WriteString("Allow: /key-usage\n")
	_, _ = b.WriteString("Allow: /legal/\n")
	disallowedPaths := []string{
		"/api/",
		"/v1/",
		"/v1beta/",
		"/backend-api/",
		"/anthropic/",
		"/antigravity/",
		"/openai/",
		"/responses",
		"/chat/",
		"/messages",
		"/embeddings",
		"/images/",
		"/videos/",
		"/internal/",
		"/setup",
		"/admin",
		"/dashboard",
		"/keys",
		"/usage",
		"/billing",
		"/orders",
		"/purchase",
		"/deposit",
		"/redeem",
		"/affiliate",
		"/profile",
		"/security",
		"/tickets",
		"/teams",
		"/connect",
		"/batch-image",
	}
	if !isSubsite {
		disallowedPaths = append(disallowedPaths,
			"/infinite-canvas",
			"/canvas",
			"/subsite-admin",
			"/subsite-apply",
		)
	}
	disallowedPaths = append(disallowedPaths,
		"/login",
		"/register",
		"/forgot-password",
		"/reset-password",
		"/email-verify",
		"/auth/",
		"/payment/",
	)
	for _, disallowed := range disallowedPaths {
		_, _ = b.WriteString("Disallow: ")
		_, _ = b.WriteString(disallowed)
		_, _ = b.WriteString("\n")
	}
	if canonicalOrigin != "" {
		_, _ = b.WriteString("\nSitemap: ")
		_, _ = b.WriteString(canonicalOrigin)
		_, _ = b.WriteString("/sitemap.xml\n")
	}
	return []byte(b.String())
}

func buildSitemapXML(canonicalOrigin string) []byte {
	var b strings.Builder
	_, _ = b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	_, _ = b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")

	type sitemapItem struct {
		path       string
		changefreq string
		priority   string
	}
	items := make([]sitemapItem, 0, 3+len(seoDocCatalog)+len(seoLegalCatalog))
	items = append(items,
		sitemapItem{path: "/", changefreq: "daily", priority: "1.0"},
		sitemapItem{path: "/model-plaza", changefreq: "daily", priority: "0.9"},
		sitemapItem{path: "/docs", changefreq: "weekly", priority: "0.9"},
	)
	for _, doc := range seoDocCatalog {
		if doc.ID == "quick-start" {
			continue
		}
		items = append(items, sitemapItem{
			path:       "/docs?page=" + url.QueryEscape(doc.ID),
			changefreq: "weekly",
			priority:   "0.8",
		})
	}
	items = append(items, sitemapItem{path: "/key-usage", changefreq: "weekly", priority: "0.6"})
	for _, legal := range seoLegalCatalog {
		items = append(items, sitemapItem{
			path:       "/legal/" + legal.ID,
			changefreq: "monthly",
			priority:   "0.4",
		})
	}

	if canonicalOrigin != "" {
		for _, item := range items {
			_, _ = b.WriteString("  <url>\n    <loc>")
			_, _ = b.WriteString(htmlpkg.EscapeString(canonicalOrigin + item.path))
			_, _ = b.WriteString("</loc>\n    <changefreq>")
			_, _ = b.WriteString(item.changefreq)
			_, _ = b.WriteString("</changefreq>\n    <priority>")
			_, _ = b.WriteString(item.priority)
			_, _ = b.WriteString("</priority>\n  </url>\n")
		}
	}

	_, _ = b.WriteString("</urlset>\n")
	return []byte(b.String())
}

func isValidIndexNowKey(key string) bool {
	if len(key) < 8 || len(key) > 128 {
		return false
	}
	for i := 0; i < len(key); i++ {
		ch := key[i]
		valid := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-'
		if !valid {
			return false
		}
	}
	return true
}

// FrontendURLProvider is an optional extension implemented by SettingService
// so SEO origin resolution can fall back to frontend_url when api_base_url is unset.
type FrontendURLProvider interface {
	GetFrontendURL(ctx context.Context) string
}

// FrontendURLWithErrorProvider is an optional extension implemented by SettingService
// that surfaces transient DB read errors alongside any config fallback value so
// SEO handlers never emit public cache headers on degraded reads.
type FrontendURLWithErrorProvider interface {
	GetFrontendURLWithError(ctx context.Context) (string, error)
}

func (s *FrontendServer) enrichConfiguredOrigin(ctx context.Context, meta *seoSiteMeta) bool {
	if s == nil || s.settings == nil || meta == nil || meta.IsSubsite || meta.ConfiguredOrigin != "" {
		return true
	}
	if p, ok := s.settings.(FrontendURLWithErrorProvider); ok && p != nil {
		raw, err := p.GetFrontendURLWithError(ctx)
		if origin := extractOriginURL(raw); origin != "" {
			meta.ConfiguredOrigin = origin
		}
		return err == nil
	}
	if p, ok := s.settings.(FrontendURLProvider); ok && p != nil {
		if origin := extractOriginURL(p.GetFrontendURL(ctx)); origin != "" {
			meta.ConfiguredOrigin = origin
		}
	}
	return true
}

func (s *FrontendServer) resolveSEOSiteMetaForRequest(c *gin.Context) (seoSiteMeta, bool) {
	tenantKey := htmlCacheTenantKey(c.Request.Context())
	version := s.settingsInjectionVersion()
	if cached := s.cache.GetForKeyAndVersion(tenantKey, version); cached != nil && cached.SEOMeta.SiteName != "" {
		meta := cached.SEOMeta
		loadedOK := true
		if !meta.IsSubsite && meta.ConfiguredOrigin == "" {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			defer cancel()
			loadedOK = s.enrichConfiguredOrigin(ctx, &meta)
		}
		return meta, loadedOK
	}

	if tenant, ok := activeSubsiteTenant(c.Request.Context()); ok {
		siteName := strings.TrimSpace(tenant.SiteName)
		if siteName == "" || strings.EqualFold(siteName, "Sub2API") {
			siteName = strings.TrimSpace(tenant.Domain)
		}
		if siteName == "" {
			siteName = seoDefaultSiteName
		}
		origin := ""
		if domain := sanitizeHostForCanonical(tenant.Domain); domain != "" {
			origin = "https://" + domain
		}
		return seoSiteMeta{
			SiteName:         siteName,
			ConfiguredOrigin: origin,
			IsSubsite:        true,
		}, true
	}

	if s.settings == nil {
		return seoSiteMeta{SiteName: seoDefaultSiteName}, false
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	settings, err := s.settings.GetPublicSettingsForInjection(ctx)
	if err != nil {
		return seoSiteMeta{SiteName: seoDefaultSiteName}, false
	}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return seoSiteMeta{SiteName: seoDefaultSiteName}, false
	}
	meta := extractSEOSiteMeta(settingsJSON)
	loadedOK := s.enrichConfiguredOrigin(ctx, &meta)
	return meta, loadedOK
}

func (s *FrontendServer) serveRobotsTxt(c *gin.Context) {
	middleware.AppendVaryHeader(c, "Host")
	middleware.AppendVaryHeader(c, "X-Forwarded-Proto")
	site, loadedOK := s.resolveSEOSiteMetaForRequest(c)
	origin, configuredOrigin := resolveCanonicalOriginWithSource(c, site)
	if loadedOK && configuredOrigin {
		c.Header("Cache-Control", "public, max-age=3600")
	} else {
		c.Header("Cache-Control", "private, no-store")
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", buildRobotsTxt(origin, site.IsSubsite))
	c.Abort()
}

func (s *FrontendServer) serveSitemapXML(c *gin.Context) {
	middleware.AppendVaryHeader(c, "Host")
	middleware.AppendVaryHeader(c, "X-Forwarded-Proto")
	site, loadedOK := s.resolveSEOSiteMetaForRequest(c)
	origin, configuredOrigin := resolveCanonicalOriginWithSource(c, site)
	if loadedOK && configuredOrigin {
		c.Header("Cache-Control", "public, max-age=3600")
	} else {
		c.Header("Cache-Control", "private, no-store")
	}
	c.Data(http.StatusOK, "application/xml; charset=utf-8", buildSitemapXML(origin))
	c.Abort()
}

func (s *FrontendServer) tryServeIndexNowKey(c *gin.Context, path string) bool {
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		return false
	}
	if _, isSubsite := activeSubsiteTenant(c.Request.Context()); isSubsite {
		return false
	}
	trimmed := strings.TrimPrefix(path, "/")
	if !strings.HasSuffix(trimmed, ".txt") || strings.Contains(trimmed, "/") {
		return false
	}
	candidateKey := strings.TrimSuffix(trimmed, ".txt")
	if !isValidIndexNowKey(candidateKey) {
		return false
	}

	if envKey := strings.TrimSpace(os.Getenv(seoIndexNowEnvKey)); isValidIndexNowKey(envKey) && candidateKey == envKey {
		middleware.AppendVaryHeader(c, "Host")
		c.Header("Cache-Control", "public, max-age=3600")
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(envKey))
		c.Abort()
		return true
	}

	if s.overrideDir != "" {
		filePath := filepath.Join(s.overrideDir, trimmed)
		info, err := os.Stat(filePath)
		if err == nil && !info.IsDir() && info.Size() <= 256 {
			raw, readErr := os.ReadFile(filePath)
			if readErr == nil && strings.TrimSpace(string(raw)) == candidateKey {
				middleware.AppendVaryHeader(c, "Host")
				c.Header("Cache-Control", "public, max-age=3600")
				c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(candidateKey))
				c.Abort()
				return true
			}
		}
	}

	return false
}
