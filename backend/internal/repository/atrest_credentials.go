package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// at-rest 加密（2026-11）的关键约定：
//
//  0. 加密写入默认关闭：SUB2API_ATREST_ENABLED 未显式设为 true（或没有有效
//     SUB2API_ATREST_KEY）时，所有写路径只写明文、credentials_cipher 保持 NULL。
//     读取路径明文优先，历史 enc:v2: 密文只在有密钥时解密、无密钥时 fail-closed。
//     开启前必须先跑真实网关请求验收（2026-11-22 全站 502 事故）。
//  1. 开启后权威副本是 accounts.credentials_cipher（enc:v2: 密文，整段
//     credentials JSON）与 proxies.password_cipher。封存行读取时密文优先，
//     未封存（双写）行明文优先。
//  2. 「双写期」写路径同时写明文列与密文列，旧二进制仍能读明文 → 回滚安全。
//  3. `-atrest-migrate` 封存（seal）明文列：删除敏感子键，写入 "_sealed": true、
//     "_sealed_keys"（敏感键名清单）以及 SQL 仍需要按值比较/分组的身份摘要
//     （"_id_api_key" 等）。封存是确定性的，因此 CAS 可以用同一函数重算出库内
//     表示，避免「明文参数永远不等于封存后的 jsonb」导致的静默 CAS 失效。
//  4. 封存后写路径通过 SQL `CASE WHEN credentials ? '_sealed'` 保持封存状态，
//     不会把明文敏感值写回明文列。
const (
	sealedCredentialsMarker  = "_sealed"
	sealedCredentialsKeysKey = "_sealed_keys"
	sealedIdentityKeyPrefix  = "_id_"
)

// sealedIdentityKeys 是封存后仍需要支持 SQL 等值比较/分组的敏感子键。
// api_key：Ollama Cloud 用量按上游 key 分组/匹配；
// access_token：受限管理员 Codex 导入按 access token 匹配既有账号。
// 其它敏感键只需要 "_sealed_keys" 里的存在性。
var sealedIdentityKeys = []string{"api_key", "access_token"}

// credentialsPlainJSON 把凭据 map 序列化成与 ent JSONB 列一致的明文 JSON。
func credentialsPlainJSON(credentials map[string]any) ([]byte, error) {
	return json.Marshal(normalizeJSONMap(credentials))
}

// credentialsPlainJSONString 同上，返回 string 以便作为 SQL 参数。
func credentialsPlainJSONString(credentials map[string]any) (string, error) {
	raw, err := credentialsPlainJSON(credentials)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// IsSealedCredentials 报告凭据 map 是否已被 -atrest-migrate 封存。
func IsSealedCredentials(credentials map[string]any) bool {
	if credentials == nil {
		return false
	}
	marker, ok := credentials[sealedCredentialsMarker].(bool)
	return ok && marker
}

// SealCredentials 计算凭据 map 的封存投影（确定性，不修改入参）：
//   - 保留全部非敏感子键（base_url / model_mapping / oauth_type / email / ...），
//     所以所有结构性 SQL 投影与判定继续工作；
//   - 删除敏感子键，改为 "_sealed": true 与 "_sealed_keys" 清单；
//   - 对 SQL 仍需比较的少量键写入域分离 SHA-256 摘要（不可逆）。
func SealCredentials(credentials map[string]any) map[string]any {
	normalized := normalizeJSONMap(credentials)
	sealed := make(map[string]any, len(normalized)+3)
	sealedKeys := make([]string, 0, len(service.SensitiveCredentialKeys))
	for key, value := range normalized {
		if service.IsSensitiveCredentialKey(key) {
			if value != nil {
				sealedKeys = append(sealedKeys, key)
			}
			continue
		}
		sealed[key] = value
	}
	sort.Strings(sealedKeys)
	sealed[sealedCredentialsMarker] = true
	if len(sealedKeys) > 0 {
		sealed[sealedCredentialsKeysKey] = sealedKeys
	}
	for _, key := range sealedIdentityKeys {
		value, ok := normalized[key].(string)
		if !ok || value == "" {
			continue
		}
		sealed[sealedIdentityKeyPrefix+key] = sealedIdentityValueDigest(key, value)
	}
	return sealed
}

// sealCredentialsJSON 返回封存投影的 JSON（用于 CAS 参数与写路径）。
func sealCredentialsJSON(credentials map[string]any) (string, error) {
	raw, err := json.Marshal(SealCredentials(credentials))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// sealedIdentityValueDigest 计算身份摘要；access_token 的 SQL 匹配会先 btrim，
// 因此摘要也按去掉首尾空白后的值计算，保证迁移前后可比较。
func sealedIdentityValueDigest(key, value string) string {
	if key == "access_token" {
		value = strings.TrimSpace(value)
	}
	return atrest.IdentityDigest(key, value)
}

// refreshTokenPresentSQL 返回「凭据带非空 refresh_token」的 SQL 谓词，同时兼容
// 历史明文行与 at-rest 封存行（封存行删除敏感值，存在性记录在 _sealed_keys 清单）。
func refreshTokenPresentSQL(column string) string {
	return `
			AND (CASE WHEN ` + column + ` ? '` + sealedCredentialsMarker + `'
				THEN COALESCE((` + column + ` -> '` + sealedCredentialsKeysKey + `') ? 'refresh_token', false)
				ELSE (` + column + ` ? 'refresh_token' AND btrim(` + column + `->>'refresh_token') <> '')
			END)`
}

// refreshTokenAbsentSQL 返回「凭据没有可用的 refresh_token」的 SQL 谓词。
func refreshTokenAbsentSQL(column string) string {
	return `(CASE WHEN ` + column + ` ? '` + sealedCredentialsMarker + `'
				THEN NOT COALESCE((` + column + ` -> '` + sealedCredentialsKeysKey + `') ? 'refresh_token', false)
				ELSE NULLIF(BTRIM(` + column + `->>'refresh_token'), '') IS NULL
			END)`
}

// sealedIdentityExpr 返回「按值比较/分组用的身份表达式」：历史明支行取明文
// api_key/access_token，封存行取域分离摘要。两种形态都可用于等值比较与分组，
// SealedIdentityDigest 提供给 SQL 参数使用：返回封存投影中该键的摘要。
func SealedIdentityDigest(key, value string) string {
	return sealedIdentityValueDigest(key, value)
}

// credentialsCipherForStorage 返回整段凭据的 enc:v2: 密文。
// 总开关关闭（默认）或未配置 SUB2API_ATREST_KEY 时返回空字符串：写入保持
// 历史明文行为、credentials_cipher 保持 NULL，绝不写出无法解密的密文。
func credentialsCipherForStorage(credentials map[string]any) (string, error) {
	if !atrest.Enabled() {
		return "", nil
	}
	plain, err := credentialsPlainJSON(credentials)
	if err != nil {
		return "", err
	}
	ciphertext, err := atrest.EncryptString(string(plain))
	if err != nil {
		return "", fmt.Errorf("encrypt account credentials: %w", err)
	}
	return ciphertext, nil
}

// credentialsStorageParams 计算写路径需要的三份表示：
// 明文 JSON（未封存行）、封存 JSON（已封存行）、密文列值（未启用密钥时为 nil）。
func credentialsStorageParams(credentials map[string]any) (plainJSON, sealedJSON string, cipher any, err error) {
	plain, err := credentialsPlainJSONString(credentials)
	if err != nil {
		return "", "", nil, err
	}
	sealed, err := sealCredentialsJSON(credentials)
	if err != nil {
		return "", "", nil, err
	}
	ciphertext, err := credentialsCipherForStorage(credentials)
	if err != nil {
		return "", "", nil, err
	}
	if ciphertext == "" {
		return plain, sealed, nil, nil
	}
	return plain, sealed, ciphertext, nil
}

// credentialsCASJSON 返回 CAS 谓词需要的两种库内表示：明文行与封存行。
// SQL 侧写成 (credentials = $plain OR credentials = $sealed) 即同时兼容两种状态。
func credentialsCASJSON(credentials map[string]any) (plainJSON, sealedJSON string, err error) {
	plain, err := credentialsPlainJSONString(credentials)
	if err != nil {
		return "", "", err
	}
	sealed, err := sealCredentialsJSON(credentials)
	if err != nil {
		return "", "", err
	}
	return plain, sealed, nil
}

// credentialsCASParam 把「明文/封存」两种表示包成单个 JSONB 参数：
//
//	{"plain": <明文 JSON>, "sealed": <封存 JSON>}
//
// 这样 CAS 谓词可以在 SQL 内按行状态取值，而参数个数与顺序保持不变：
//
//	(CASE WHEN credentials ? '_sealed'
//	      THEN ($N::jsonb -> 'sealed')
//	      ELSE ($N::jsonb -> 'plain') END) = credentials
//
// 既避免「明文参数永远不等于封存行」造成的静默 CAS 失效，也不引入两套 SQL。
func credentialsCASParam(credentials map[string]any) (string, error) {
	plain, sealed, err := credentialsCASJSON(credentials)
	if err != nil {
		return "", err
	}
	wrapped, err := json.Marshal(map[string]json.RawMessage{
		"plain":  json.RawMessage(plain),
		"sealed": json.RawMessage(sealed),
	})
	if err != nil {
		return "", err
	}
	return string(wrapped), nil
}

// credentialsCASParamFromSnapshotJSON 同 credentialsCASParam，输入为 service 层
// Grok 凭据快照的 CredentialsJSON（明文 JSON）。
func credentialsCASParamFromSnapshotJSON(snapshotJSON string) (string, error) {
	var credentials map[string]any
	if err := json.Unmarshal([]byte(snapshotJSON), &credentials); err != nil {
		return "", fmt.Errorf("decode credentials snapshot: %w", err)
	}
	return credentialsCASParam(credentials)
}

// credentialsCASMatchSQL 生成「库内 credentials 与 CAS 参数相等」的 SQL 谓词。
// column 为列表达式（如 "a.credentials"），placeholder 为 $N。
func credentialsCASMatchSQL(column, placeholder string) string {
	return `(CASE WHEN ` + column + ` ? '` + sealedCredentialsMarker + `'
			THEN (` + placeholder + `::jsonb -> 'sealed')
			ELSE (` + placeholder + `::jsonb -> 'plain')
		END)`
}

// credentialsCASWriteSQL 生成写路径的 SET 表达式：
//   - 当本次写入带有有效密文（cipherPlaceholder 非 NULL）时，按行现有状态保持封存与否并刷新密文列；
//   - 当静态加密写关闭（cipherPlaceholder 为 NULL）时，写完整明文并清掉 credentials_cipher，
//     防止封存行保留旧密文导致后续 GetByID 读回轮换前的旧 token。
func credentialsCASWriteSQL(column, placeholder, cipherPlaceholder string) string {
	if cipherPlaceholder != "" {
		return `credentials = (CASE WHEN ` + column + ` ? '` + sealedCredentialsMarker + `' AND ` + cipherPlaceholder + `::text IS NOT NULL
			THEN (` + placeholder + `::jsonb -> 'sealed')
			ELSE (` + placeholder + `::jsonb -> 'plain')
		END), credentials_cipher = ` + cipherPlaceholder
	}
	return `credentials = (CASE WHEN ` + column + ` ? '` + sealedCredentialsMarker + `'
			THEN (` + placeholder + `::jsonb -> 'sealed')
			ELSE (` + placeholder + `::jsonb -> 'plain')
		END)`
}

// decryptCredentialsCipher 解密 credentials_cipher；空值返回 nil。
// 解密失败是硬错误：绝不能把密文当业务凭据向上返回。
func decryptCredentialsCipher(ciphertext string) (map[string]any, error) {
	if strings.TrimSpace(ciphertext) == "" {
		return nil, nil
	}
	plain, err := atrest.DecryptString(ciphertext)
	if err != nil {
		return nil, err
	}
	var credentials map[string]any
	if err := json.Unmarshal([]byte(plain), &credentials); err != nil {
		return nil, fmt.Errorf("decode decrypted credentials: %w", err)
	}
	return normalizeJSONMap(credentials), nil
}

// decodePlainCredentials 解析明文列。usable 表示这份明文可以直接当业务值使用：
// 非空且不是 -atrest-migrate 的封存投影（"\_sealed": true）。
func decodePlainCredentials(plainJSON []byte) (map[string]any, bool, error) {
	if len(plainJSON) == 0 || string(plainJSON) == "null" {
		return map[string]any{}, false, nil
	}
	var credentials map[string]any
	if err := json.Unmarshal(plainJSON, &credentials); err != nil {
		return nil, false, fmt.Errorf("decode stored credentials: %w", err)
	}
	normalized := normalizeJSONMap(credentials)
	if len(normalized) == 0 || IsSealedCredentials(normalized) {
		return normalized, false, nil
	}
	return normalized, true, nil
}

// decodeCredentialsStored 从数据库读到的两列还原完整凭据。
//
// 读取路径明文优先（2026-11-22 事故修复）：明文列有可用内容时直接返回明文，
// 不再让「密文列存在但密钥缺失/失效」把请求绑死；只有封存行（明文列只剩结构
// 键）或明文列为空时才解密 credentials_cipher，解密失败 fail-closed，绝不把
// 密文当业务值返回。
func decodeCredentialsStored(plainJSON []byte, ciphertext string) (map[string]any, error) {
	plain, usable, err := decodePlainCredentials(plainJSON)
	if err != nil {
		return nil, err
	}
	if usable {
		return plain, nil
	}
	if strings.TrimSpace(ciphertext) != "" {
		return decryptCredentialsCipher(ciphertext)
	}
	return plain, nil
}

// credentialsJSONEqual 近似 jsonb 等值：Go map 序列化键有序，用于替代
// 原先 SQL 里的 `credentials IS DISTINCT FROM $1::jsonb` 判定。
func credentialsJSONEqual(left, right map[string]any) bool {
	leftJSON, leftErr := json.Marshal(normalizeJSONMap(left))
	rightJSON, rightErr := json.Marshal(normalizeJSONMap(right))
	return leftErr == nil && rightErr == nil && string(leftJSON) == string(rightJSON)
}

// jsonSubvalueEqual 比较两个 JSON 子值是否等价（替代 jsonb 子键等值比较）。
func jsonSubvalueEqual(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && string(leftJSON) == string(rightJSON)
}

var (
	jsonNullBytes            = []byte("null")
	jsonEmptyObjBytes        = []byte("{}")
	jsonTrueBytes            = []byte("true")
	sealedMarkerJSONKeyBytes = []byte(`"` + sealedCredentialsMarker + `"`)
)

// accountCredentialsFromRawBytes decodes accounts.credentials with a zero-map fast
// path for sealed production rows ("_sealed": true) when credentials_cipher is valid,
// while strictly preserving plaintext-override semantics when "_sealed" is absent.
func accountCredentialsFromRawBytes(accountID int64, credentialsRaw []byte, credentialsCipher *string) (map[string]any, error) {
	ciphertext := strings.TrimSpace(derefString(credentialsCipher))
	trimmed := bytes.TrimSpace(credentialsRaw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, jsonNullBytes) || bytes.Equal(trimmed, jsonEmptyObjBytes) {
		if ciphertext == "" {
			return map[string]any{}, nil
		}
		credentials, err := decryptCredentialsCipher(ciphertext)
		if err != nil {
			logger.LegacyPrintf("repository.account",
				"[AtRest] credentials_cipher decrypt failed: account=%d err=%v", accountID, err)
			return nil, fmt.Errorf("account %d credentials cannot be decrypted: %w", accountID, err)
		}
		return credentials, nil
	}
	if ciphertext != "" && bytes.Contains(trimmed, sealedMarkerJSONKeyBytes) {
		var probe struct {
			Sealed json.RawMessage `json:"_sealed"`
		}
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			return nil, fmt.Errorf("unmarshal accounts.credentials (id=%d): %w", accountID, err)
		}
		if bytes.Equal(bytes.TrimSpace(probe.Sealed), jsonTrueBytes) {
			credentials, err := decryptCredentialsCipher(ciphertext)
			if err != nil {
				logger.LegacyPrintf("repository.account",
					"[AtRest] credentials_cipher decrypt failed: account=%d err=%v", accountID, err)
				return nil, fmt.Errorf("account %d credentials cannot be decrypted: %w", accountID, err)
			}
			return credentials, nil
		}
	}

	var rawCreds map[string]any
	if err := json.Unmarshal(trimmed, &rawCreds); err != nil {
		return nil, fmt.Errorf("unmarshal accounts.credentials (id=%d): %w", accountID, err)
	}
	if rawCreds == nil {
		rawCreds = map[string]any{}
	}
	if len(rawCreds) > 0 && !IsSealedCredentials(rawCreds) {
		return rawCreds, nil
	}
	if ciphertext == "" {
		return rawCreds, nil
	}
	credentials, err := decryptCredentialsCipher(ciphertext)
	if err != nil {
		logger.LegacyPrintf("repository.account",
			"[AtRest] credentials_cipher decrypt failed: account=%d err=%v", accountID, err)
		return nil, fmt.Errorf("account %d credentials cannot be decrypted: %w", accountID, err)
	}
	return credentials, nil
}

// accountCredentialsFromStored 返回账号的权威凭据：明文优先，封存行才用密文。
//
// 2026-11-22 事故的直接原因就是读取「密文优先」：密文列存在但环境密钥被删除后
// 网关读不到 api_key，全站 502。现在明文列有可用内容时直接返回明文；封存行
// （明文列只有结构键）或明文为空时才解密，解密失败 fail-closed。
func accountCredentialsFromStored(accountID int64, rawCredentials map[string]any, credentialsCipher *string) (map[string]any, error) {
	plain := copyJSONMap(normalizeJSONMap(rawCredentials))
	if len(plain) > 0 && !IsSealedCredentials(plain) {
		return plain, nil
	}
	ciphertext := derefString(credentialsCipher)
	if strings.TrimSpace(ciphertext) == "" {
		return plain, nil
	}
	credentials, err := decryptCredentialsCipher(ciphertext)
	if err != nil {
		logger.LegacyPrintf("repository.account",
			"[AtRest] credentials_cipher decrypt failed: account=%d err=%v", accountID, err)
		return nil, fmt.Errorf("account %d credentials cannot be decrypted: %w", accountID, err)
	}
	return credentials, nil
}

// accountCredentialsWriteState 读取账号当前是否已封存（用于更新路径，兼容 PostgreSQL 与 SQLite）。
func accountCredentialsWriteState(ctx context.Context, exec sqlQueryer, id int64) (bool, error) {
	var raw []byte
	if err := scanSingleRow(
		ctx,
		exec,
		`SELECT credentials FROM accounts WHERE id = $1 AND deleted_at IS NULL`,
		[]any{id},
		&raw,
	); err != nil {
		return false, err
	}
	var credentials map[string]any
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &credentials); err != nil {
			return false, fmt.Errorf("decode account %d credentials write state: %w", id, err)
		}
	}
	return IsSealedCredentials(credentials), nil
}

// isAccountCredentialsSealed 报告账号当前在库明文列是否处于封存投影状态。
func isAccountCredentialsSealed(ctx context.Context, exec sqlExecutor, id int64) (bool, error) {
	rows, err := exec.QueryContext(ctx, `
		SELECT COALESCE(credentials, '{}'::jsonb) ? '`+sealedCredentialsMarker+`'
		FROM accounts
		WHERE id = $1 AND deleted_at IS NULL
	`, id)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var sealed bool
	if err := rows.Scan(&sealed); err != nil {
		return false, err
	}
	return sealed, rows.Err()
}

// lockAndFindSealedAccountsInBatch locks all matching accounts in deterministic
// id order (FOR UPDATE) and returns the IDs whose credentials column holds a
// sealed projection (`_sealed`). Used by BulkUpdate when sealing is disabled
// so sealed rows are rejected BEFORE timer cancellation or UPDATE executes.
func lockAndFindSealedAccountsInBatch(ctx context.Context, exec sqlExecutor, ids []int64, requireAPIKey bool) ([]int64, error) {
	query := "SELECT id, (COALESCE(credentials, '{}'::jsonb) ? '" + sealedCredentialsMarker + "') FROM accounts WHERE id = ANY($1) AND deleted_at IS NULL"
	args := []any{pq.Array(ids)}
	if adminID, fullPool, scoped := service.AccountOwnerScopeDetail(ctx); scoped && !fullPool {
		query += " AND created_by = $2"
		args = append(args, adminID)
	}
	if requireAPIKey {
		query += " AND type = '" + service.AccountTypeAPIKey + "'"
	}
	rows, err := exec.QueryContext(ctx, query+" ORDER BY id FOR UPDATE", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var sealedIDs []int64
	for rows.Next() {
		var (
			id     int64
			sealed bool
		)
		if err := rows.Scan(&id, &sealed); err != nil {
			return nil, err
		}
		if sealed {
			sealedIDs = append(sealedIDs, id)
		}
	}
	return sealedIDs, rows.Err()
}

// refreshAccountCredentialsCipher 在「只改了 credentials 明文列」的写路径之后，
// 同事务刷新 credentials_cipher。封存行读取时密文优先：不刷新会让这次结构键
// 修改在下一次读取时被旧密文覆盖（模型白名单自动同步、jsonb_set 类更新）。
// 总开关关闭时本函数不会被调用（写路径只写明文）。
func refreshAccountCredentialsCipher(ctx context.Context, exec sqlExecutor, id int64, mutate func(map[string]any)) error {
	rows, err := exec.QueryContext(ctx, `
		SELECT credentials, COALESCE(credentials_cipher, '')
		FROM accounts
		WHERE id = $1 AND deleted_at IS NULL
		FOR UPDATE
	`, id)
	if err != nil {
		return err
	}
	if !rows.Next() {
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			return rowsErr
		}
		return nil
	}
	var (
		plainJSON []byte
		cipher    string
	)
	scanErr := rows.Scan(&plainJSON, &cipher)
	_ = rows.Close()
	if scanErr != nil {
		return scanErr
	}
	credentials, err := decodeCredentialsStored(plainJSON, cipher)
	if err != nil {
		return err
	}
	if IsSealedCredentials(credentials) {
		return fmt.Errorf("account %d is sealed but credentials_cipher is empty", id)
	}
	mutate(credentials)
	ciphertext, err := credentialsCipherForStorage(credentials)
	if err != nil {
		return err
	}
	if ciphertext == "" {
		return nil
	}
	_, err = exec.ExecContext(ctx, `UPDATE accounts SET credentials_cipher = $1 WHERE id = $2`, ciphertext, id)
	return err
}
