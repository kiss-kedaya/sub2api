package clientprivacy

import (
	"bytes"
	"regexp"
	"strings"
)

// Vendor promo, social contact, and relay account-hint patterns.
// All patterns are precompiled once and gated behind zero-allocation byte
// prefilters so clean ASCII headers and legitimate OpenAI/Anthropic/Gemini/
// DeepSeek API errors never enter the regexp engine.
var (
	// Bare social/invite URLs without a scheme (plus bare www.<host>/path) so
	// handles/invite codes after the slash are redacted as a single unit before
	// domainPattern runs.
	bareSocialInviteURLPattern = regexp.MustCompile(
		`(?i)(^|[^a-z0-9_./:-])((?:(?:t\.me|telegram\.me|telegram\.dog|discord\.gg|wa\.me|chat\.whatsapp\.com|line\.me|(?:qm|jq|pd|wpa|weixin|wx|mp\.weixin)\.qq\.com)/|discord\.com/invite/|www\.(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}/)[^\s<>"'\\，。；：！？（）【】《》、]+)`,
	)

	// Full social/invite URLs (including http(s)://) detected for unredacted
	// groups via HasVendorPromo/HasVendorPromoBytes. Official vendor hosts in
	// publicVendorHosts are never listed here.
	socialInviteURLWithSchemePattern = regexp.MustCompile(
		`(?i)(?:https?://)?(?:(?:t\.me|telegram\.me|telegram\.dog|discord\.gg|wa\.me|chat\.whatsapp\.com|line\.me|(?:qm|jq|pd|wpa|weixin|wx|mp\.weixin)\.qq\.com)/|discord\.com/invite/)[^\s<>"'\\，。；：！？（）【】《》、]+`,
	)

	// Chinese QQ / community group / QQ support phrases (with optional QQ number).
	qqGroupPattern = regexp.MustCompile(
		`(?i)(^|[^a-z0-9_])((?:(?:请|可|欢迎)?(?:加入|加|进入|进|联系|咨询))?(?:官方|售后|交流|用户|通知|客服|福利|技术|内测|vip)?(?:(?:qq|q|企鹅)\s*(?:群号|交流群|售后群|用户群|通知群|福利群|技术群|群|客服|号)|(?:客服|联系)\s*qq|(?:售后|交流|用户|通知|福利|官方|技术|内测)群|加群|进群|群号)(?:[\s:：=#-]*[(（【\[]\s*[1-9][0-9]{4,11}\s*[)）】\]]|[\s:：=#-]*[1-9][0-9]{4,11})?)`,
	)

	// ASCII QQ number references (e.g. "QQ: 123456789", "QQ group 123456789").
	qqASCIIPattern = regexp.MustCompile(
		`(?i)(^|[^a-z0-9_])(qq(?:\s*(?:group|id|no\.?|number))?(?:\s*[:：=#-]\s*|\s+)[1-9][0-9]{4,11})\b`,
	)

	// Chinese WeChat / V信 / 公众号 phrases.
	wechatCNPattern = regexp.MustCompile(
		`(?i)(^|[^a-z0-9_])((?:(?:请|可|欢迎)?(?:加|添加|联系|咨询|关注|扫码关注))?(?:官方|企业|客服|售后)?(?:微信(?:公众号|小程序|群|客服|号)?|v\s*信(?:号|客服|群)?|公众号)(?:\s*[:：=]?\s*(?:【[^】\r\n]{1,40}】|「[^」\r\n]{1,40}」|\[[^\]\r\n]{1,40}\]|[A-Za-z0-9_][A-Za-z0-9_+-]{2,31}))?)`,
	)

	// ASCII WeChat / VX / WX contact handles. Bare vx/wx without Chinese
	// context requires an explicit delimiter or a handle containing digits/underscores
	// so normal English tokens (e.g. "AVX2") are never matched.
	wechatASCIIPattern = regexp.MustCompile(
		`(?i)(^|[^a-z0-9_])((?:(?:(?:请|可|欢迎)?(?:加|添加|联系|咨询))?(?:客服|售后)?(?:vx|wx)(?:号|群|客服)?\s*[:：=]\s*[A-Za-z0-9_][A-Za-z0-9_+-]{2,31}|(?:(?:请|可|欢迎)?(?:加|添加|联系|咨询)|(?:客服|售后))(?:vx|wx)(?:号|群|客服)?(?:\s+[A-Za-z0-9_][A-Za-z0-9_+-]{2,31})?|(?:vx|wx)(?:号|群|客服)(?:\s+[A-Za-z0-9_][A-Za-z0-9_+-]{2,31})?|(?:vx|wx)\s+[A-Za-z0-9_-]*[0-9_][A-Za-z0-9_+-]{2,31}|wechat(?:\s*(?:id|group|support))?(?:\s*[:：=]\s*|\s+)[A-Za-z0-9_][A-Za-z0-9_+-]{2,31}))`,
	)

	// Telegram / TG / 电报 / 飞机 group, channel, or handle references.
	telegramContactPattern = regexp.MustCompile(
		`(?i)(^|[^a-z0-9_])((?:(?:请|可|欢迎)?(?:加入|加|进入|进|联系|咨询|关注))?(?:官方|售后|交流|用户|通知|客服|福利)?(?:(?:tg|telegram|电报|小?飞机)\s*(?:通知群|交流群|售后群|群号|群|频道|客服|号)|(?:tg|telegram)\s*(?:group|channel|bot|support)|(?:电报|小?飞机))(?:\s*[:：=]?\s*@?[A-Za-z0-9_]{3,32})?|(?:tg|telegram)\s*(?:[:：=]\s*@?[A-Za-z0-9_]{3,32}|\s+@[A-Za-z0-9_]{3,32}))`,
	)

	// Chinese vendor promo, relay self-identification, support, and key/token
	// regeneration hints. Excludes the urlKeeper private-use placeholder range
	// (\x{E000}-\x{E01F}) so preserved official vendor links are never swallowed.
	vendorPromoHintPattern = regexp.MustCompile(
		`(?i)` +
			`(?:(?:您的|当前|该|此)?(?:api\s*)?(?:key|令牌|密钥|秘钥)\s*(?:已(?:经)?(?:作废|失效|过期|禁用|停用|封禁|吊销|删除)|已被(?:作废|禁用|停用|封禁|吊销|删除))` +
			`|(?:(?:请|可)?(?:前往|登录|访问|到)(?:本站|本平台|官方|[^\s，。；：！？,.!?;:（）()【】\[\]\x{E000}-\x{E01F}]{0,12})?(?:官网|控制台|后台|中转站)?|(?:请|可)?(?:前往|登录|访问|到)?(?:官网|控制台|后台|中转站))?(?:重新(?:创建|生成|申请|获取)|更换|换个)\s*(?:新的?)?(?:api\s*)?(?:key|令牌|密钥|秘钥)` +
			`|(?:(?:如有|若有)(?:疑问|问题)[，,\s]*)?(?:(?:请|可)?(?:联系|咨询|找))?(?:官方|在线|人工|售后|平台)?(?:客服|站长|售后)` +
			`|(?:(?:如有|若有)(?:疑问|问题)[，,\s]*)?(?:请|可)?(?:联系|咨询)(?:平台|系统|站点)?管理员` +
			`|(?:(?:请|可|欢迎)?(?:前往|登录|访问|使用|进入|点击))(?:本站|本平台|[^\s，。；：！？,.!?;:（）()【】\[\]\x{E000}-\x{E01F}]{0,12})?(?:官方)?(?:官网(?:地址|链接|入口|充值|控制台)?|官方网站|中转(?:站|平台|服务|api)|发卡(?:网|站|平台))` +
			`|(?:本站|本平台|官方)?(?:官网(?:地址|链接|入口|充值|控制台)?|官方网站|中转(?:站|平台|服务|api)|发卡(?:网|站|平台))` +
			`|(?:(?:请|可)?(?:前往|登录|访问)?(?:本站|本平台|控制台|后台)?)(?:自助|在线|扫码|卡密)?(?:充值|续费|购买(?:额度|套餐|卡密))` +
			`|(?:本站|本平台)(?:已更换(?:新?域名|新?地址)?|维护|公告|地址|域名|额度|余额|暂停|恢复)` +
			`|(?:已更换|更换|获取|查看)?(?:最新|备用|新)(?:域名|地址|官网|入口))`,
	)
)

// chinesePromoAnchorStrings and chinesePromoAnchorBytes are exact UTF-8 anchor
// literals checked with SIMD strings.Contains / bytes.Contains before any
// Chinese promo/contact regex executes.
var chinesePromoAnchorStrings = []string{
	"群", "企鹅", "微信", "V信", "v信", "V 信", "v 信", "公众号", "电报", "飞机",
	"客服", "站长", "售后", "官网", "中转", "发卡", "本站", "本平台",
	"充值", "续费", "购买", "域名", "最新地址", "备用地址", "新地址",
	"重新创建", "重新生成", "重新申请", "重新获取", "作废", "已失效", "已过期",
	"已禁用", "已被禁用", "已停用", "已被停用", "已封禁", "已被封禁", "已吊销", "已被吊销",
	"已删除", "已被删除", "更换", "换个", "管理员",
}

var chinesePromoAnchorBytes = func() [][]byte {
	out := make([][]byte, len(chinesePromoAnchorStrings))
	for i, s := range chinesePromoAnchorStrings {
		out[i] = []byte(s)
	}
	return out
}()

// isASCIIContactPair checks a 2-byte ASCII window inside the existing
// single-pass byte scan to detect candidate social/contact keywords without
// extra passes or allocations.
func isASCIIContactPair(prev, cur byte) bool {
	p := prev | 0x20
	c := cur | 0x20
	switch p {
	case 'q':
		return c == 'q' // qq
	case 'v':
		return c == 'x' // vx
	case 'w':
		return c == 'x' || c == 'e' // wx, we(chat)
	case 't':
		return c == 'g' // tg
	case 'e':
		return c == 'g' // tel(eg)ram
	}
	return false
}

// containsASCIIFold reports whether s contains needle (which must be lowercase
// ASCII) using an allocation-free byte scan.
func containsASCIIFold(s, needle string) bool {
	n := len(needle)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := needle[0]
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		if (s[i] | 0x20) != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			b := s[i+j]
			nb := needle[j]
			if nb >= 'a' && nb <= 'z' {
				if (b | 0x20) != nb {
					match = false
					break
				}
			} else if b != nb {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// containsASCIIFoldBytes is the []byte counterpart of containsASCIIFold with
// zero allocations.
func containsASCIIFoldBytes(b []byte, needle string) bool {
	n := len(needle)
	if n == 0 {
		return true
	}
	if len(b) < n {
		return false
	}
	first := needle[0]
	limit := len(b) - n
	for i := 0; i <= limit; i++ {
		if (b[i] | 0x20) != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			c := b[i+j]
			nb := needle[j]
			if nb >= 'a' && nb <= 'z' {
				if (c | 0x20) != nb {
					match = false
					break
				}
			} else if c != nb {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func mayContainBareInviteURL(s string) bool {
	return containsASCIIFold(s, "t.me/") ||
		containsASCIIFold(s, "telegram.") ||
		containsASCIIFold(s, "discord.") ||
		containsASCIIFold(s, "qq.com/") ||
		containsASCIIFold(s, "wa.me/") ||
		containsASCIIFold(s, "whatsapp.com/") ||
		containsASCIIFold(s, "line.me/") ||
		containsASCIIFold(s, "www.")
}

func mayContainSocialInviteURLBytes(b []byte) bool {
	return containsASCIIFoldBytes(b, "t.me/") ||
		containsASCIIFoldBytes(b, "telegram.") ||
		containsASCIIFoldBytes(b, "discord.") ||
		containsASCIIFoldBytes(b, "qq.com/") ||
		containsASCIIFoldBytes(b, "wa.me/") ||
		containsASCIIFoldBytes(b, "whatsapp.com/") ||
		containsASCIIFoldBytes(b, "line.me/")
}

func mayContainASCIIContact(s string) bool {
	return containsASCIIFold(s, "qq") ||
		containsASCIIFold(s, "vx") ||
		containsASCIIFold(s, "wx") ||
		containsASCIIFold(s, "wechat") ||
		containsASCIIFold(s, "tg") ||
		containsASCIIFold(s, "telegram")
}

func mayContainASCIIContactBytes(b []byte) bool {
	return containsASCIIFoldBytes(b, "qq") ||
		containsASCIIFoldBytes(b, "vx") ||
		containsASCIIFoldBytes(b, "wx") ||
		containsASCIIFoldBytes(b, "wechat") ||
		containsASCIIFoldBytes(b, "tg") ||
		containsASCIIFoldBytes(b, "telegram")
}

func mayContainChinesePromo(s string) bool {
	for _, kw := range chinesePromoAnchorStrings {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func mayContainChinesePromoBytes(b []byte) bool {
	for _, kw := range chinesePromoAnchorBytes {
		if bytes.Contains(b, kw) {
			return true
		}
	}
	return false
}

// redactVendorPromo masks bare third-party invite links, QQ/WeChat/Telegram
// contact handles, and vendor promo/account hints. It uses flags collected in
// redactText's existing single-pass scan to skip all regexes on clean text.
func redactVendorPromo(out string, hasNonASCII, hasASCIIContactPair, hasSpace, hasAlphaBeforeDelim, hasAt, hasDot, hasSlash bool) string {
	if hasDot && hasSlash && mayContainBareInviteURL(out) && bareSocialInviteURLPattern.MatchString(out) {
		out = bareSocialInviteURLPattern.ReplaceAllString(out, `${1}`+redacted)
	}

	checkCN := hasNonASCII && mayContainChinesePromo(out)
	checkASCII := hasASCIIContactPair && (hasSpace || hasAlphaBeforeDelim || hasAt || hasNonASCII) && mayContainASCIIContact(out)
	if !checkCN && !checkASCII {
		return out
	}

	if checkCN && qqGroupPattern.MatchString(out) {
		out = qqGroupPattern.ReplaceAllString(out, `${1}`+redacted)
	}
	if checkASCII && qqASCIIPattern.MatchString(out) {
		out = qqASCIIPattern.ReplaceAllString(out, `${1}`+redacted)
	}
	if checkCN && wechatCNPattern.MatchString(out) {
		out = wechatCNPattern.ReplaceAllString(out, `${1}`+redacted)
	}
	if checkASCII && wechatASCIIPattern.MatchString(out) {
		out = wechatASCIIPattern.ReplaceAllString(out, `${1}`+redacted)
	}
	if (checkCN || checkASCII) && telegramContactPattern.MatchString(out) {
		out = telegramContactPattern.ReplaceAllString(out, `${1}`+redacted)
	}
	if checkCN && vendorPromoHintPattern.MatchString(out) {
		out = vendorPromoHintPattern.ReplaceAllString(out, redacted)
	}
	return out
}

// HasVendorPromo reports whether input contains third-party vendor promo,
// social contact (QQ/WeChat/VX/Telegram), or relay account/key hints.
// Clean ASCII and clean non-ASCII API error strings return false with zero
// allocations.
func HasVendorPromo(input string) bool {
	if len(input) == 0 {
		return false
	}
	if len(input) > maxInputBytes {
		return false
	}
	var (
		hasNonASCII, hasASCIIContactPair     bool
		hasSpace, hasAlphaBeforeDelim, hasAt bool
		hasDot, hasSlash                     bool
		hasEscape                            bool
		prev                                 byte
	)
	for i := 0; i < len(input); i++ {
		c := input[i]
		if c >= 0x80 {
			hasNonASCII = true
			prev = c
			continue
		}
		if i > 0 && isASCIIContactPair(prev, c) {
			hasASCIIContactPair = true
		}
		switch c {
		case ' ', '\t', '\n', '\r', '\f':
			hasSpace = true
		case ':', '=', '-', '#':
			if isASCIIAlpha(prev) || prev == '.' || prev == '"' || prev == '\'' || prev == ' ' || prev == '\t' {
				hasAlphaBeforeDelim = true
			}
		case '@':
			hasAt = true
		case '.':
			hasDot = true
		case '/':
			hasSlash = true
			if prev == '\\' {
				hasEscape = true
			}
		case '&':
			hasEscape = true
		case 'u', 'U':
			if prev == '\\' {
				hasEscape = true
			}
		}
		prev = c
	}

	if hasVendorPromoScanned(input, hasNonASCII, hasASCIIContactPair, hasSpace, hasAlphaBeforeDelim, hasAt, hasDot, hasSlash) {
		return true
	}
	if !hasEscape {
		return false
	}
	decoded, ok := decodeDiagnosticText(input)
	if !ok {
		return true
	}
	if decoded == input {
		return false
	}
	return hasVendorPromoDecoded(decoded)
}

// HasVendorPromoBytes is the zero-allocation []byte fast path of HasVendorPromo
// used at gateway error boundaries when group-level generic redaction is off.
func HasVendorPromoBytes(input []byte) bool {
	if len(input) == 0 || len(input) > maxInputBytes {
		return false
	}
	var (
		hasNonASCII, hasASCIIContactPair     bool
		hasSpace, hasAlphaBeforeDelim, hasAt bool
		hasDot, hasSlash                     bool
		hasEscape                            bool
		prev                                 byte
	)
	for i := 0; i < len(input); i++ {
		c := input[i]
		if c >= 0x80 {
			hasNonASCII = true
			prev = c
			continue
		}
		if i > 0 && isASCIIContactPair(prev, c) {
			hasASCIIContactPair = true
		}
		switch c {
		case ' ', '\t', '\n', '\r', '\f':
			hasSpace = true
		case ':', '=', '-', '#':
			if isASCIIAlpha(prev) || prev == '.' || prev == '"' || prev == '\'' || prev == ' ' || prev == '\t' {
				hasAlphaBeforeDelim = true
			}
		case '@':
			hasAt = true
		case '.':
			hasDot = true
		case '/':
			hasSlash = true
			if prev == '\\' {
				hasEscape = true
			}
		case '&':
			hasEscape = true
		case 'u', 'U':
			if prev == '\\' {
				hasEscape = true
			}
		}
		prev = c
	}

	checkURL := hasDot && hasSlash && mayContainSocialInviteURLBytes(input)
	checkCN := hasNonASCII && mayContainChinesePromoBytes(input)
	checkASCII := hasASCIIContactPair && (hasSpace || hasAlphaBeforeDelim || hasAt || hasNonASCII) && mayContainASCIIContactBytes(input)
	if !checkURL && !checkCN && !checkASCII && !hasEscape {
		return false
	}
	s := string(input)
	if checkURL && socialInviteURLWithSchemePattern.MatchString(s) {
		return true
	}
	if checkCN && (qqGroupPattern.MatchString(s) || wechatCNPattern.MatchString(s) || telegramContactPattern.MatchString(s) || vendorPromoHintPattern.MatchString(s)) {
		return true
	}
	if checkASCII && (qqASCIIPattern.MatchString(s) || wechatASCIIPattern.MatchString(s) || telegramContactPattern.MatchString(s)) {
		return true
	}
	if !hasEscape {
		return false
	}
	decoded, ok := decodeDiagnosticText(s)
	if !ok {
		return true
	}
	if decoded == s {
		return false
	}
	return hasVendorPromoDecoded(decoded)
}

func hasVendorPromoDecoded(decoded string) bool {
	var (
		hasNonASCII, hasASCIIContactPair     bool
		hasSpace, hasAlphaBeforeDelim, hasAt bool
		hasDot, hasSlash                     bool
		prev                                 byte
	)
	for i := 0; i < len(decoded); i++ {
		c := decoded[i]
		if c >= 0x80 {
			hasNonASCII = true
			prev = c
			continue
		}
		if i > 0 && isASCIIContactPair(prev, c) {
			hasASCIIContactPair = true
		}
		switch c {
		case ' ', '\t', '\n', '\r', '\f':
			hasSpace = true
		case ':', '=', '-', '#':
			if isASCIIAlpha(prev) || prev == '.' || prev == '"' || prev == '\'' || prev == ' ' || prev == '\t' {
				hasAlphaBeforeDelim = true
			}
		case '@':
			hasAt = true
		case '.':
			hasDot = true
		case '/':
			hasSlash = true
		}
		prev = c
	}
	return hasVendorPromoScanned(decoded, hasNonASCII, hasASCIIContactPair, hasSpace, hasAlphaBeforeDelim, hasAt, hasDot, hasSlash)
}

func hasVendorPromoScanned(s string, hasNonASCII, hasASCIIContactPair, hasSpace, hasAlphaBeforeDelim, hasAt, hasDot, hasSlash bool) bool {
	if hasDot && hasSlash && (containsASCIIFold(s, "t.me/") ||
		containsASCIIFold(s, "telegram.") ||
		containsASCIIFold(s, "discord.") ||
		containsASCIIFold(s, "qq.com/") ||
		containsASCIIFold(s, "wa.me/") ||
		containsASCIIFold(s, "whatsapp.com/") ||
		containsASCIIFold(s, "line.me/")) {
		if socialInviteURLWithSchemePattern.MatchString(s) {
			return true
		}
	}
	checkCN := hasNonASCII && mayContainChinesePromo(s)
	checkASCII := hasASCIIContactPair && (hasSpace || hasAlphaBeforeDelim || hasAt || hasNonASCII) && mayContainASCIIContact(s)
	if !checkCN && !checkASCII {
		return false
	}
	if checkCN && (qqGroupPattern.MatchString(s) || wechatCNPattern.MatchString(s) || telegramContactPattern.MatchString(s) || vendorPromoHintPattern.MatchString(s)) {
		return true
	}
	if checkASCII && (qqASCIIPattern.MatchString(s) || wechatASCIIPattern.MatchString(s) || telegramContactPattern.MatchString(s)) {
		return true
	}
	return false
}
