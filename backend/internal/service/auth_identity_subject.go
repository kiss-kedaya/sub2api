package service

import (
	"strings"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/pkg/authsubject"
)

// AuthIdentitySubjectKey 是登录匹配与身份查重的统一入口。
//
// 迁移策略（阶段 A → 阶段 C）：
//  1. 阶段 A 起，写入路径写 keyed 盲索引 hash 与展示前缀；
//  2. 阶段 B 起，明文列默认不再写入（由 security.auth_subject_plaintext_dual_write
//     控制，默认 false），只有过渡窗口才双写；更新路径在关闭时显式写 NULL；
//  3. 查询路径始终 hash 优先、过渡期回退明文列，保证「已回填」与
//     「未回填」的行都能登录；
//  4. 全量部署 + 回填校验通过后，运维 SQL 清空历史明文；OR 的明文分支自然失效
//     （NULL 不命中），不需要再改代码删除回退路径。
//
// 哈希是 HMAC-SHA256(installation key, domain|provider_type|subject)：
// 安装密钥由 repository/security_secret_bootstrap.go 在启动时注入，
// 数据库泄露但没有安装密钥时无法离线反推 email 等低熵 subject。
const (
	// AuthSubjectHashHexLen 与 *_subject_hash 列宽一致。
	AuthSubjectHashHexLen = authsubject.HashHexLen
	// AuthSubjectPrefixMaxLen 与 *_subject_prefix 列宽一致。
	AuthSubjectPrefixMaxLen = authsubject.PrefixColumnLen
)

var (
	// authIdentityMetadataSensitiveKeys 是 identity/channel metadata 中不允许
	// 持久化的 subject 派生字段。写路径统一走 SanitizeAuthIdentityMetadata，
	// 历史行由运维 SQL 一次性 scrub。
	authIdentityMetadataSensitiveKeys = map[string]struct{}{
		"subject":          {},
		"provider_subject": {},
		"union_id":         {},
		"unionid":          {},
		"openid":           {},
		"channel_subject":  {},
		"corp_user_id":     {},
		"synthetic_email":  {},
		"email":            {},
	}
	// authIdentityClaimsSensitiveKeys 是 pending 会话 claims 中要丢弃的
	// subject 明文键（channel_subject 单独替换成 hash/prefix）。
	authIdentityClaimsSensitiveKeys = map[string]struct{}{
		"subject":          {},
		"provider_subject": {},
		"union_id":         {},
		"unionid":          {},
		"openid":           {},
		"channel_subject":  {},
	}
)

// ConfigureAuthSubjectHashKey 在安装密钥 bootstrap 之后注入 keyed hash 的安装密钥。
func ConfigureAuthSubjectHashKey(installationKeyHex string) error {
	return authsubject.ConfigureInstallationKey(installationKeyHex)
}

// AuthSubjectHashKeyConfigured 报告 keyed hash 的安装密钥是否已注入。
func AuthSubjectHashKeyConfigured() bool {
	return authsubject.InstallationKeyConfigured()
}

// authSubjectPlaintextDualWrite 控制过渡期是否继续把 subject 明文写进
// auth_identities / auth_identity_channels / pending_auth_sessions 的明文列。
//
// 默认 false（只写 keyed hash + 前缀）：数据库被 dump 时不再出现第三方身份
// 原文。读路径仍然保留「hash 优先 + 明文回退」，所以回填前的历史行不受影响；
// 只有新的写入不再制造新的明文。过渡期可用配置
// security.auth_subject_plaintext_dual_write=true 恢复旧的双写行为
// （旧二进制混跑 / 回滚窗口）。
var authSubjectPlaintextDualWrite atomic.Bool

// ConfigureAuthSubjectPlaintextDualWrite 在启动阶段注入明文双写开关。
func ConfigureAuthSubjectPlaintextDualWrite(enabled bool) {
	authSubjectPlaintextDualWrite.Store(enabled)
}

// AuthSubjectPlaintextDualWriteEnabled 报告当前是否还在写 subject 明文列。
func AuthSubjectPlaintextDualWriteEnabled() bool {
	return authSubjectPlaintextDualWrite.Load()
}

// NormalizeAuthSubject 返回参与哈希与明文比对的规范形式。
func NormalizeAuthSubject(subject string) string {
	return authsubject.Normalize(subject)
}

// HashAuthIdentitySubject 返回 auth_identities.provider_subject 的 keyed 盲索引。
func HashAuthIdentitySubject(providerType, subject string) string {
	return authsubject.HashIdentity(providerType, subject)
}

// HashAuthChannelSubject 返回 auth_identity_channels.channel_subject 的 keyed 盲索引。
func HashAuthChannelSubject(providerType, subject string) string {
	return authsubject.HashChannel(providerType, subject)
}

// AuthSubjectPrefixFromHash 返回后台展示用的短前缀（取自盲索引，不含 subject 原文）。
func AuthSubjectPrefixFromHash(hashValue string) string {
	return authsubject.PrefixFromHash(hashValue)
}

// MaskAuthSubjectPrefix 把落库前缀渲染成掩码。
func MaskAuthSubjectPrefix(prefix string) string {
	return authsubject.MaskPrefix(prefix)
}

// MaskAuthSubjectHash 把盲索引渲染成掩码。
func MaskAuthSubjectHash(hashValue string) string {
	return authsubject.MaskPrefix(authsubject.PrefixFromHash(hashValue))
}

// IsAuthSubjectHash 判断字符串是否形如 HMAC-SHA256 hex 摘要（迁移期辅助判断）。
func IsAuthSubjectHash(value string) bool {
	return authsubject.IsHash(value)
}

// SealAuthSubjectValue 用安装密钥封存 pending 会话里的 subject 明文。
func SealAuthSubjectValue(plaintext string) (string, error) {
	return authsubject.SealSensitive(plaintext)
}

// IsAuthSubjectSealed 判断值是否被安装密钥封存（pending 会话用）。
func IsAuthSubjectSealed(value string) bool {
	return authsubject.IsSealed(value)
}

// PendingAuthSubjectPlaintext 读取 pending 会话里的 subject：
//   - 新会话是 "enc:sub:v1:" 密文，用安装密钥解开；
//   - 历史在途会话是明文，原样返回；
//   - 解密失败返回空串（调用方仍有 hash 列可完成匹配）。
func PendingAuthSubjectPlaintext(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	plaintext, sealed, err := authsubject.OpenSensitive(value)
	if !sealed {
		return value
	}
	if err != nil {
		return ""
	}
	return strings.TrimSpace(plaintext)
}

// AuthSubjectPlaintext 安全地读取 ent 里可空的 subject / channel_subject。
func AuthSubjectPlaintext(subject *string) string {
	if subject == nil {
		return ""
	}
	return strings.TrimSpace(*subject)
}

// AuthSubjectColumns 返回 (hash, prefix, plaintext) 三列的值。
//
// hash/prefix 是唯一落库的产物；plaintext 只在
// ConfigureAuthSubjectPlaintextDualWrite(true) 的过渡窗口里才回填明文列，
// 其余路径（hash 回退匹配、封存 pending subject）仍需要原文，所以函数保留
// 第三个返回值。
func AuthSubjectColumns(providerType, subject string, hashFn func(providerType, subject string) string) (string, string, string) {
	normalized := authsubject.Normalize(subject)
	hashValue := hashFn(providerType, normalized)
	return hashValue, authsubject.PrefixFromHash(hashValue), normalized
}

// AuthSubjectMatch holds the keyed blind-index hash and optional plaintext fallback
// used by parameterized SQL queries on auth_identities / auth_identity_channels.
type AuthSubjectMatch struct {
	Hash      string
	Plaintext string
}

// NewAuthIdentitySubjectMatch 构造「按明文 subject 匹配身份」的查询条件：
// hash 命中，或过渡期明文命中。
func NewAuthIdentitySubjectMatch(providerType, subject string) AuthSubjectMatch {
	normalized := authsubject.Normalize(subject)
	return AuthSubjectMatch{
		Hash:      authsubject.HashIdentity(providerType, normalized),
		Plaintext: normalized,
	}
}

// NewAuthIdentitySubjectHashMatch 用「库里已存 hash + 过渡期明文」匹配身份。
// hashValue 为空（历史未回填的 pending 会话）时只按明文匹配；两者都为空时 fail-closed。
func NewAuthIdentitySubjectHashMatch(providerType, hashValue, plaintext string) AuthSubjectMatch {
	hashValue = strings.TrimSpace(hashValue)
	plaintext = authsubject.Normalize(plaintext)
	if hashValue == "" && plaintext == "" {
		return AuthSubjectMatch{
			Hash: authsubject.HashIdentity(providerType, ""),
		}
	}
	return AuthSubjectMatch{
		Hash:      hashValue,
		Plaintext: plaintext,
	}
}

// NewAuthChannelSubjectMatch 构造「按明文 channel_subject 匹配渠道」的查询条件：
// hash 命中，或过渡期明文命中。
func NewAuthChannelSubjectMatch(providerType, channelSubject string) AuthSubjectMatch {
	normalized := authsubject.Normalize(channelSubject)
	return AuthSubjectMatch{
		Hash:      authsubject.HashChannel(providerType, normalized),
		Plaintext: normalized,
	}
}

// NewAuthChannelSubjectHashMatch 用库里已存的 hash + 明文匹配渠道。
func NewAuthChannelSubjectHashMatch(providerType, hashValue, plaintext string) AuthSubjectMatch {
	hashValue = strings.TrimSpace(hashValue)
	plaintext = authsubject.Normalize(plaintext)
	if hashValue == "" && plaintext == "" {
		return AuthSubjectMatch{
			Hash: authsubject.HashChannel(providerType, ""),
		}
	}
	return AuthSubjectMatch{
		Hash:      hashValue,
		Plaintext: plaintext,
	}
}

// ApplyAuthIdentitySubject 给新建或更新身份写入 keyed hash + 展示前缀。
// 明文列只在 security.auth_subject_plaintext_dual_write=true 的过渡窗口写入；
// 关闭时置为 nil（UPDATE 时显式清成 NULL），避免继续产生可逆的第三方身份原文。
func ApplyAuthIdentitySubject(identity *AuthIdentity, providerType, subject string) {
	if identity == nil {
		return
	}
	hashValue, prefix, plaintext := AuthSubjectColumns(providerType, subject, authsubject.HashIdentity)
	identity.ProviderSubjectHash = &hashValue
	identity.ProviderSubjectPrefix = &prefix
	if AuthSubjectPlaintextDualWriteEnabled() {
		identity.ProviderSubject = &plaintext
	} else {
		identity.ProviderSubject = nil
	}
}

// ApplyAuthIdentitySubjectOnlyHash 给身份只写 hash 与展示前缀（明文列置 nil）。
func ApplyAuthIdentitySubjectOnlyHash(identity *AuthIdentity, hashValue, prefix string) {
	if identity == nil {
		return
	}
	h := strings.TrimSpace(hashValue)
	p := strings.TrimSpace(prefix)
	identity.ProviderSubjectHash = &h
	identity.ProviderSubjectPrefix = &p
	identity.ProviderSubject = nil
}

// ApplyAuthIdentitySubjectToUpdate 在改 subject 时同步刷新 hash 与展示前缀。
// 明文双写关闭时显式把明文列清成 NULL：改绑/合并后不能留下旧 subject 原文。
func ApplyAuthIdentitySubjectToUpdate(patch *AuthIdentityUpdate, providerType, subject string) {
	if patch == nil {
		return
	}
	hashValue, prefix, plaintext := AuthSubjectColumns(providerType, subject, authsubject.HashIdentity)
	patch.SetSubject = true
	patch.ProviderSubjectHash = &hashValue
	patch.ProviderSubjectPrefix = &prefix
	if AuthSubjectPlaintextDualWriteEnabled() {
		patch.ProviderSubject = &plaintext
	} else {
		patch.ProviderSubject = nil
	}
}

// ApplyAuthChannelSubject 给渠道写入 keyed hash + 展示前缀。
// 明文列只在安全开关打开（过渡期）时写入，默认保持 nil。
func ApplyAuthChannelSubject(channel *AuthIdentityChannel, providerType, channelSubject string) {
	if channel == nil {
		return
	}
	hashValue, prefix, plaintext := AuthSubjectColumns(providerType, channelSubject, authsubject.HashChannel)
	channel.ChannelSubjectHash = &hashValue
	channel.ChannelSubjectPrefix = &prefix
	if AuthSubjectPlaintextDualWriteEnabled() {
		channel.ChannelSubject = &plaintext
	} else {
		channel.ChannelSubject = nil
	}
}

// ApplyAuthChannelSubjectOnlyHash 给渠道只写 hash 与展示前缀（明文列置 nil）。
func ApplyAuthChannelSubjectOnlyHash(channel *AuthIdentityChannel, hashValue, prefix string) {
	if channel == nil {
		return
	}
	h := strings.TrimSpace(hashValue)
	p := strings.TrimSpace(prefix)
	channel.ChannelSubjectHash = &h
	channel.ChannelSubjectPrefix = &p
	channel.ChannelSubject = nil
}

// ApplyAuthChannelSubjectToUpdate 在改 channel subject 时同步刷新 hash 与展示前缀。
// 明文双写关闭时显式把明文列清成 NULL。
func ApplyAuthChannelSubjectToUpdate(patch *AuthIdentityChannelUpdate, providerType, channelSubject string) {
	if patch == nil {
		return
	}
	hashValue, prefix, plaintext := AuthSubjectColumns(providerType, channelSubject, authsubject.HashChannel)
	patch.SetSubject = true
	patch.ChannelSubjectHash = &hashValue
	patch.ChannelSubjectPrefix = &prefix
	if AuthSubjectPlaintextDualWriteEnabled() {
		patch.ChannelSubject = &plaintext
	} else {
		patch.ChannelSubject = nil
	}
}

// ApplyPendingAuthSubject 给新建 pending 会话写入 keyed hash + 展示前缀。
//
// 明文双写打开时（过渡期）额外把 subject 用安装密钥 AES-256-GCM 封存进
// provider_subject 列，完成流程时解出原文给旧兼容路径/identity 双写用；
// 关闭时（默认）该列保持 nil，完成流程只靠 hash + 展示前缀落库，
// 不再需要在库里保留任何可还原的 subject 材料。
func ApplyPendingAuthSubject(session *PendingAuthSession, providerType, subject string) error {
	if session == nil {
		return nil
	}
	hashValue, prefix, plaintext := AuthSubjectColumns(providerType, subject, authsubject.HashIdentity)
	session.ProviderSubjectHash = &hashValue
	session.ProviderSubjectPrefix = &prefix
	if plaintext == "" || !AuthSubjectPlaintextDualWriteEnabled() {
		session.ProviderSubject = nil
		return nil
	}
	sealed, err := authsubject.SealSensitive(plaintext)
	if err != nil {
		return err
	}
	session.ProviderSubject = &sealed
	return nil
}

// AuthIdentitySubjectHashConflictColumns 返回 upsert 时用于去重的唯一索引列。
func AuthIdentitySubjectHashConflictColumns() []string {
	return []string{
		"provider_type",
		"provider_key",
		"provider_subject_hash",
	}
}

// AuthChannelSubjectHashConflictColumns 返回渠道 upsert 时用于去重的唯一索引列。
func AuthChannelSubjectHashConflictColumns() []string {
	return []string{
		"provider_type",
		"provider_key",
		"channel",
		"channel_app_id",
		"channel_subject_hash",
	}
}

// SanitizeAuthIdentityMetadata 返回 metadata 的安全副本：
// 去掉 subject 派生字段（subject/unionid/openid/channel_subject/...）与
// 派生的 synthetic_email，保留展示需要的 display_name/avatar/username/source。
func SanitizeAuthIdentityMetadata(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		if _, sensitive := authIdentityMetadataSensitiveKeys[key]; sensitive {
			continue
		}
		out[key] = sanitizeAuthMetadataValue(value)
	}
	return out
}

func sanitizeAuthMetadataValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return SanitizeAuthIdentityMetadata(typed)
	case []any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, sanitizeAuthMetadataValue(item))
		}
		return items
	default:
		return value
	}
}

// SanitizeOAuthIdentityClaims 返回 pending 会话 claims 的安全副本：
//   - 丢弃 subject 明文键（subject/provider_subject/union_id/unionid/openid）；
//   - 把 channel_subject 替换成 channel_subject_hash + channel_subject_prefix；
//   - 保留钉钉同步等功能依赖的字段（email/username/nickname/corp_user_id/
//     primary_dept_id/issuer/suggested_*/aff_code）。
//
// 会话本身只存活分钟级，但数据库被 dump 时不应出现第三方身份原文。
func SanitizeOAuthIdentityClaims(providerType string, claims map[string]any) map[string]any {
	if len(claims) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(claims)+2)
	for key, value := range claims {
		if _, sensitive := authIdentityClaimsSensitiveKeys[key]; sensitive {
			continue
		}
		out[key] = sanitizeAuthMetadataValue(value)
	}
	if rawChannelSubject, ok := claims["channel_subject"]; ok {
		if channelSubject, ok := rawChannelSubject.(string); ok && strings.TrimSpace(channelSubject) != "" {
			channelHash, prefix, _ := AuthSubjectColumns(providerType, channelSubject, authsubject.HashChannel)
			out["channel_subject_hash"] = channelHash
			out["channel_subject_prefix"] = prefix
			// 历史数据里可能有 channel subject 被当成 canonical identity subject 的行，
			// 另存一份 identity 域 hash，供 pending 流程无明文回查。
			out["channel_subject_identity_hash"] = authsubject.HashIdentity(providerType, channelSubject)
			if sealed, err := authsubject.SealSensitive(channelSubject); err == nil {
				out["channel_subject_sealed"] = sealed
			}
		}
	}
	return out
}
