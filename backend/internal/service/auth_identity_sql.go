package service

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/lib/pq"
)

// ErrAuthIdentityNotSingular is returned when a lookup expected at most one row
// but matched multiple rows (matching Ent's Only() fail-closed invariant).
var ErrAuthIdentityNotSingular = errors.New("auth identity query returned more than one row")

var validAuthIdentityProviderTypes = map[string]struct{}{
	"email":    {},
	"github":   {},
	"google":   {},
	"linuxdo":  {},
	"oidc":     {},
	"wechat":   {},
	"dingtalk": {},
}

var validPendingAuthSessionIntents = map[string]struct{}{
	"login":                        {},
	"bind_current_user":            {},
	"adopt_existing_user_by_email": {},
}

func validateAuthIdentityProviderType(value string) error {
	if value == "" || len(value) > 20 {
		return fmt.Errorf("invalid auth provider type %q", value)
	}
	if _, ok := validAuthIdentityProviderTypes[value]; ok {
		return nil
	}
	return fmt.Errorf("invalid auth provider type %q", value)
}

func validatePendingAuthSessionIntent(value string) error {
	if value == "" || len(value) > 40 {
		return fmt.Errorf("invalid pending auth intent %q", value)
	}
	if _, ok := validPendingAuthSessionIntents[value]; ok {
		return nil
	}
	return fmt.Errorf("invalid pending auth intent %q", value)
}

// AuthIdentity represents a row in auth_identities.
type AuthIdentity struct {
	ID                    int64          `json:"id,omitempty"`
	UserID                int64          `json:"user_id,omitempty"`
	ProviderType          string         `json:"provider_type,omitempty"`
	ProviderKey           string         `json:"provider_key,omitempty"`
	ProviderSubject       *string        `json:"provider_subject,omitempty"`
	ProviderSubjectHash   *string        `json:"provider_subject_hash,omitempty"`
	ProviderSubjectPrefix *string        `json:"provider_subject_prefix,omitempty"`
	VerifiedAt            *time.Time     `json:"verified_at,omitempty"`
	Issuer                *string        `json:"issuer,omitempty"`
	Metadata              map[string]any `json:"metadata,omitempty"`
	CreatedAt             time.Time      `json:"created_at,omitempty"`
	UpdatedAt             time.Time      `json:"updated_at,omitempty"`
}

// AuthIdentityChannel represents a row in auth_identity_channels.
type AuthIdentityChannel struct {
	ID                   int64          `json:"id,omitempty"`
	IdentityID           int64          `json:"identity_id,omitempty"`
	ProviderType         string         `json:"provider_type,omitempty"`
	ProviderKey          string         `json:"provider_key,omitempty"`
	Channel              string         `json:"channel,omitempty"`
	ChannelAppID         string         `json:"channel_app_id,omitempty"`
	ChannelSubject       *string        `json:"channel_subject,omitempty"`
	ChannelSubjectHash   *string        `json:"channel_subject_hash,omitempty"`
	ChannelSubjectPrefix *string        `json:"channel_subject_prefix,omitempty"`
	Metadata             map[string]any `json:"metadata,omitempty"`
	CreatedAt            time.Time      `json:"created_at,omitempty"`
	UpdatedAt            time.Time      `json:"updated_at,omitempty"`

	// Identity is populated by join queries (ListAuthIdentityChannelsWithIdentity).
	Identity *AuthIdentity `json:"-"`
}

// IdentityAdoptionDecision represents a row in identity_adoption_decisions.
type IdentityAdoptionDecision struct {
	ID                   int64     `json:"id,omitempty"`
	PendingAuthSessionID int64     `json:"pending_auth_session_id,omitempty"`
	IdentityID           *int64    `json:"identity_id,omitempty"`
	AdoptDisplayName     bool      `json:"adopt_display_name,omitempty"`
	AdoptAvatar          bool      `json:"adopt_avatar,omitempty"`
	DecidedAt            time.Time `json:"decided_at,omitempty"`
	CreatedAt            time.Time `json:"created_at,omitempty"`
	UpdatedAt            time.Time `json:"updated_at,omitempty"`
}

// PendingAuthSession represents a row in pending_auth_sessions.
type PendingAuthSession struct {
	ID                       int64          `json:"id,omitempty"`
	SessionToken             string         `json:"session_token,omitempty"`
	Intent                   string         `json:"intent,omitempty"`
	ProviderType             string         `json:"provider_type,omitempty"`
	ProviderKey              string         `json:"provider_key,omitempty"`
	ProviderSubject          *string        `json:"provider_subject,omitempty"`
	ProviderSubjectHash      *string        `json:"provider_subject_hash,omitempty"`
	ProviderSubjectPrefix    *string        `json:"provider_subject_prefix,omitempty"`
	TargetUserID             *int64         `json:"target_user_id,omitempty"`
	RedirectTo               string         `json:"redirect_to,omitempty"`
	ResolvedEmail            string         `json:"resolved_email,omitempty"`
	RegistrationPasswordHash string         `json:"registration_password_hash,omitempty"`
	UpstreamIdentityClaims   map[string]any `json:"upstream_identity_claims,omitempty"`
	LocalFlowState           map[string]any `json:"local_flow_state,omitempty"`
	BrowserSessionKey        string         `json:"browser_session_key,omitempty"`
	CompletionCodeHash       string         `json:"completion_code_hash,omitempty"`
	CompletionCodeExpiresAt  *time.Time     `json:"completion_code_expires_at,omitempty"`
	EmailVerifiedAt          *time.Time     `json:"email_verified_at,omitempty"`
	PasswordVerifiedAt       *time.Time     `json:"password_verified_at,omitempty"`
	TotpVerifiedAt           *time.Time     `json:"totp_verified_at,omitempty"`
	ExpiresAt                time.Time      `json:"expires_at,omitempty"`
	ConsumedAt               *time.Time     `json:"consumed_at,omitempty"`
	CreatedAt                time.Time      `json:"created_at,omitempty"`
	UpdatedAt                time.Time      `json:"updated_at,omitempty"`
}

// AuthIdentitySQLExecutor is satisfied by *ent.Client, tx.Client(), *sql.DB, and *sql.Tx.
type AuthIdentitySQLExecutor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*stdsql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (stdsql.Result, error)
}

// IsAuthIdentitySQLNotFound reports whether err represents a missing row from
// database/sql or Ent.
func IsAuthIdentitySQLNotFound(err error) bool {
	return err != nil && (errors.Is(err, stdsql.ErrNoRows) || dbent.IsNotFound(err))
}

// IsAuthIdentitySQLConstraintError reports whether err represents a SQL
// constraint violation across PostgreSQL (23xxx), SQLite, and Ent.
func IsAuthIdentitySQLConstraintError(err error) bool {
	if err == nil {
		return false
	}
	if dbent.IsConstraintError(err) {
		return true
	}
	var pgErr *pq.Error
	if errors.As(err, &pgErr) {
		return strings.HasPrefix(string(pgErr.Code), "23")
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "constraint failed") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "foreign key constraint") ||
		strings.Contains(msg, "not null constraint") ||
		strings.Contains(msg, "check constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "duplicate entry")
}

func authSQLPlaceholders(start, count int) string {
	if count <= 0 {
		return ""
	}
	var sb strings.Builder
	sb.Grow(count * 4)
	for i := 0; i < count; i++ {
		if i > 0 {
			_ = sb.WriteByte(',')
		}
		_ = sb.WriteByte('$')
		_, _ = sb.WriteString(strconv.Itoa(start + i))
	}
	return sb.String()
}

func authNullableStringArg(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func authNullableInt64Arg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func authNullableTimeArg(v *time.Time) any {
	if v == nil {
		return nil
	}
	return v.UTC()
}

func authMarshalJSONB(m map[string]any, label string) (string, error) {
	if m == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal %s: %w", label, err)
	}
	return string(raw), nil
}

func authUnmarshalJSONB(raw []byte, label string) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unmarshal %s: %w", label, err)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func authSubjectWhereClause(colPrefix, hashCol, plainCol string, startIdx int, match AuthSubjectMatch) (string, []any, int) {
	hashVal := strings.TrimSpace(match.Hash)
	plainVal := strings.TrimSpace(match.Plaintext)
	switch {
	case hashVal != "" && plainVal != "":
		return fmt.Sprintf("(%s%s = $%d OR %s%s = $%d)", colPrefix, hashCol, startIdx, colPrefix, plainCol, startIdx+1),
			[]any{hashVal, plainVal}, startIdx + 2
	case hashVal != "":
		return fmt.Sprintf("%s%s = $%d", colPrefix, hashCol, startIdx),
			[]any{hashVal}, startIdx + 1
	case plainVal != "":
		return fmt.Sprintf("%s%s = $%d", colPrefix, plainCol, startIdx),
			[]any{plainVal}, startIdx + 1
	default:
		return "1 = 0", nil, startIdx
	}
}

func authExecRowsAffected(ctx context.Context, exec AuthIdentitySQLExecutor, query string, args ...any) (int64, error) {
	if exec == nil {
		return 0, errors.New("nil auth identity sql executor")
	}
	res, err := exec.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func authQueryCount(ctx context.Context, exec AuthIdentitySQLExecutor, query string, args ...any) (count int, err error) {
	if exec == nil {
		return 0, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		return 0, rows.Err()
	}
	if err = rows.Scan(&count); err != nil {
		return 0, err
	}
	return count, rows.Err()
}

func authQueryInt64List(ctx context.Context, exec AuthIdentitySQLExecutor, query string, args ...any) (ids []int64, err error) {
	if exec == nil {
		return nil, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	ids = make([]int64, 0)
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// --- AuthIdentity SQL helpers ---

const authIdentityColumns = `
	id, user_id, provider_type, provider_key,
	provider_subject, provider_subject_hash, provider_subject_prefix,
	verified_at, issuer, metadata, created_at, updated_at`

func scanAuthIdentityRow(rows *stdsql.Rows) (*AuthIdentity, error) {
	var (
		rec         AuthIdentity
		subject     stdsql.NullString
		subjectHash stdsql.NullString
		subjectPref stdsql.NullString
		verifiedAt  stdsql.NullTime
		issuer      stdsql.NullString
		metadataRaw []byte
	)
	if err := rows.Scan(
		&rec.ID,
		&rec.UserID,
		&rec.ProviderType,
		&rec.ProviderKey,
		&subject,
		&subjectHash,
		&subjectPref,
		&verifiedAt,
		&issuer,
		&metadataRaw,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if subject.Valid {
		v := subject.String
		rec.ProviderSubject = &v
	}
	if subjectHash.Valid {
		v := strings.TrimSpace(subjectHash.String)
		rec.ProviderSubjectHash = &v
	}
	if subjectPref.Valid {
		v := subjectPref.String
		rec.ProviderSubjectPrefix = &v
	}
	if verifiedAt.Valid {
		v := verifiedAt.Time
		rec.VerifiedAt = &v
	}
	if issuer.Valid {
		v := issuer.String
		rec.Issuer = &v
	}
	meta, err := authUnmarshalJSONB(metadataRaw, "auth_identities.metadata")
	if err != nil {
		return nil, err
	}
	rec.Metadata = meta
	return &rec, nil
}

func queryAuthIdentityRows(ctx context.Context, exec AuthIdentitySQLExecutor, query string, args ...any) (records []*AuthIdentity, err error) {
	if exec == nil {
		return nil, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	records = make([]*AuthIdentity, 0)
	for rows.Next() {
		rec, scanErr := scanAuthIdentityRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		records = append(records, rec)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

func querySingleAuthIdentity(ctx context.Context, exec AuthIdentitySQLExecutor, query string, args ...any) (rec *AuthIdentity, err error) {
	if exec == nil {
		return nil, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, stdsql.ErrNoRows
	}
	rec, err = scanAuthIdentityRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrAuthIdentityNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return rec, nil
}

// GetAuthIdentityByID loads a single auth_identities row by primary key.
func GetAuthIdentityByID(ctx context.Context, exec AuthIdentitySQLExecutor, id int64) (*AuthIdentity, error) {
	return querySingleAuthIdentity(ctx, exec, `SELECT `+authIdentityColumns+` FROM auth_identities WHERE id = $1`, id)
}

// GetAuthIdentityByProviderSubject loads the unique auth_identities row matching
// (provider_type, provider_key) and subject (hash OR plaintext fallback).
// Returns stdsql.ErrNoRows if none found, or ErrAuthIdentityNotSingular if >1 matched.
func GetAuthIdentityByProviderSubject(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	providerType, providerKey string,
	match AuthSubjectMatch,
) (*AuthIdentity, error) {
	subClause, subArgs, _ := authSubjectWhereClause("", "provider_subject_hash", "provider_subject", 3, match)
	args := make([]any, 0, 2+len(subArgs))
	args = append(args, providerType, providerKey)
	args = append(args, subArgs...)
	query := `SELECT ` + authIdentityColumns + ` FROM auth_identities WHERE provider_type = $1 AND provider_key = $2 AND ` + subClause + ` LIMIT 2`
	return querySingleAuthIdentity(ctx, exec, query, args...)
}

// ListAuthIdentitiesByProviderKeysAndSubject returns all matching auth_identities rows ordered by id ASC.
func ListAuthIdentitiesByProviderKeysAndSubject(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	providerType string,
	providerKeys []string,
	match AuthSubjectMatch,
) ([]*AuthIdentity, error) {
	if len(providerKeys) == 0 {
		return []*AuthIdentity{}, nil
	}
	args := make([]any, 0, 1+len(providerKeys)+2)
	args = append(args, providerType)
	for _, k := range providerKeys {
		args = append(args, k)
	}
	nextIdx := 2 + len(providerKeys)
	subClause, subArgs, _ := authSubjectWhereClause("", "provider_subject_hash", "provider_subject", nextIdx, match)
	args = append(args, subArgs...)
	query := `SELECT ` + authIdentityColumns + ` FROM auth_identities WHERE provider_type = $1 AND provider_key IN (` +
		authSQLPlaceholders(2, len(providerKeys)) + `) AND ` + subClause + ` ORDER BY id ASC`
	return queryAuthIdentityRows(ctx, exec, query, args...)
}

// ListAuthIdentitiesByUserID loads all auth_identities rows for userID ordered by id ASC.
func ListAuthIdentitiesByUserID(ctx context.Context, exec AuthIdentitySQLExecutor, userID int64) ([]*AuthIdentity, error) {
	return queryAuthIdentityRows(
		ctx, exec,
		`SELECT `+authIdentityColumns+` FROM auth_identities WHERE user_id = $1 ORDER BY id ASC`,
		userID,
	)
}

// ListAuthIdentitiesByUserAndProvider loads all auth_identities rows for (userID, providerType) ordered by id ASC.
func ListAuthIdentitiesByUserAndProvider(ctx context.Context, exec AuthIdentitySQLExecutor, userID int64, providerType string) ([]*AuthIdentity, error) {
	return queryAuthIdentityRows(
		ctx, exec,
		`SELECT `+authIdentityColumns+` FROM auth_identities WHERE user_id = $1 AND provider_type = $2 ORDER BY id ASC`,
		userID, providerType,
	)
}

// ListAuthIdentityIDsByUserID loads all auth_identities IDs owned by userID.
func ListAuthIdentityIDsByUserID(ctx context.Context, exec AuthIdentitySQLExecutor, userID int64) ([]int64, error) {
	return authQueryInt64List(ctx, exec, `SELECT id FROM auth_identities WHERE user_id = $1 ORDER BY id ASC`, userID)
}

// ListAuthIdentityIDsByUserAndProvider loads auth_identities IDs owned by userID for providerType.
func ListAuthIdentityIDsByUserAndProvider(ctx context.Context, exec AuthIdentitySQLExecutor, userID int64, providerType string) ([]int64, error) {
	return authQueryInt64List(
		ctx, exec,
		`SELECT id FROM auth_identities WHERE user_id = $1 AND provider_type = $2 ORDER BY id ASC`,
		userID, providerType,
	)
}

// CountAuthIdentitiesForUser counts auth_identities rows for userID matching
// providerType, optional providerKeys, and subject match.
func CountAuthIdentitiesForUser(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	userID int64,
	providerType string,
	providerKeys []string,
	match AuthSubjectMatch,
) (int, error) {
	args := []any{userID, providerType}
	where := []string{"user_id = $1", "provider_type = $2"}
	nextIdx := 3
	if len(providerKeys) > 0 {
		where = append(where, "provider_key IN ("+authSQLPlaceholders(nextIdx, len(providerKeys))+")")
		for _, k := range providerKeys {
			args = append(args, k)
		}
		nextIdx += len(providerKeys)
	}
	subClause, subArgs, _ := authSubjectWhereClause("", "provider_subject_hash", "provider_subject", nextIdx, match)
	where = append(where, subClause)
	args = append(args, subArgs...)
	return authQueryCount(ctx, exec, `SELECT COUNT(*) FROM auth_identities WHERE `+strings.Join(where, " AND "), args...)
}

// HasAuthIdentityForUser reports whether at least one auth_identities row exists for userID.
func HasAuthIdentityForUser(ctx context.Context, exec AuthIdentitySQLExecutor, userID int64) (exists bool, err error) {
	if exec == nil {
		return false, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(ctx, `SELECT 1 FROM auth_identities WHERE user_id = $1 LIMIT 1`, userID)
	if err != nil {
		return false, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		return false, rows.Err()
	}
	return true, rows.Err()
}

// CountAuthIdentitiesByUserID counts all auth_identities rows for userID (optionally filtered by providerType when non-empty).
func CountAuthIdentitiesByUserID(ctx context.Context, exec AuthIdentitySQLExecutor, userID int64, providerType string) (int, error) {
	if providerType == "" {
		return authQueryCount(ctx, exec, `SELECT COUNT(*) FROM auth_identities WHERE user_id = $1`, userID)
	}
	return authQueryCount(ctx, exec, `SELECT COUNT(*) FROM auth_identities WHERE user_id = $1 AND provider_type = $2`, userID, providerType)
}

var (
	authIdentityCreateHookMu sync.RWMutex
	authIdentityCreateHook   func(ctx context.Context, identity *AuthIdentity) error
)

// SetAuthIdentityCreateHookForTest installs an optional hook invoked before inserting
// into auth_identities. Returns a restore function suitable for t.Cleanup.
func SetAuthIdentityCreateHookForTest(fn func(ctx context.Context, identity *AuthIdentity) error) func() {
	authIdentityCreateHookMu.Lock()
	prev := authIdentityCreateHook
	authIdentityCreateHook = fn
	authIdentityCreateHookMu.Unlock()
	return func() {
		authIdentityCreateHookMu.Lock()
		authIdentityCreateHook = prev
		authIdentityCreateHookMu.Unlock()
	}
}

func runAuthIdentityCreateHook(ctx context.Context, identity *AuthIdentity) error {
	authIdentityCreateHookMu.RLock()
	fn := authIdentityCreateHook
	authIdentityCreateHookMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(ctx, identity)
}

// CreateAuthIdentity inserts a row into auth_identities and returns the persisted row.
func CreateAuthIdentity(ctx context.Context, exec AuthIdentitySQLExecutor, identity *AuthIdentity) (*AuthIdentity, error) {
	if identity == nil {
		return nil, errors.New("auth identity is nil")
	}
	if err := runAuthIdentityCreateHook(ctx, identity); err != nil {
		return nil, err
	}
	if err := validateAuthIdentityProviderType(identity.ProviderType); err != nil {
		return nil, err
	}
	if identity.ProviderKey == "" {
		return nil, errors.New("auth identity provider_key must not be empty")
	}
	now := time.Now().UTC()
	createdAt := identity.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = createdAt.UTC()
	}
	updatedAt := identity.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	} else {
		updatedAt = updatedAt.UTC()
	}
	metaJSON, err := authMarshalJSONB(identity.Metadata, "auth_identities.metadata")
	if err != nil {
		return nil, err
	}
	const query = `
		INSERT INTO auth_identities (
			user_id, provider_type, provider_key,
			provider_subject, provider_subject_hash, provider_subject_prefix,
			verified_at, issuer, metadata, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING ` + authIdentityColumns
	return querySingleAuthIdentity(
		ctx, exec, query,
		identity.UserID,
		identity.ProviderType,
		identity.ProviderKey,
		authNullableStringArg(identity.ProviderSubject),
		authNullableStringArg(identity.ProviderSubjectHash),
		authNullableStringArg(identity.ProviderSubjectPrefix),
		authNullableTimeArg(identity.VerifiedAt),
		authNullableStringArg(identity.Issuer),
		metaJSON,
		createdAt,
		updatedAt,
	)
}

// InsertAuthIdentityDoNothing inserts a row into auth_identities with ON CONFLICT DO NOTHING.
// Returns (true, nil) if a new row was inserted, or (false, nil) if skipped due to conflict.
func InsertAuthIdentityDoNothing(ctx context.Context, exec AuthIdentitySQLExecutor, identity *AuthIdentity) (bool, error) {
	if identity == nil {
		return false, errors.New("auth identity is nil")
	}
	if err := runAuthIdentityCreateHook(ctx, identity); err != nil {
		return false, err
	}
	if err := validateAuthIdentityProviderType(identity.ProviderType); err != nil {
		return false, err
	}
	if identity.ProviderKey == "" {
		return false, errors.New("auth identity provider_key must not be empty")
	}
	now := time.Now().UTC()
	createdAt := identity.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = createdAt.UTC()
	}
	updatedAt := identity.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	} else {
		updatedAt = updatedAt.UTC()
	}
	metaJSON, err := authMarshalJSONB(identity.Metadata, "auth_identities.metadata")
	if err != nil {
		return false, err
	}
	const query = `
		INSERT INTO auth_identities (
			user_id, provider_type, provider_key,
			provider_subject, provider_subject_hash, provider_subject_prefix,
			verified_at, issuer, metadata, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT DO NOTHING`
	affected, err := authExecRowsAffected(
		ctx, exec, query,
		identity.UserID,
		identity.ProviderType,
		identity.ProviderKey,
		authNullableStringArg(identity.ProviderSubject),
		authNullableStringArg(identity.ProviderSubjectHash),
		authNullableStringArg(identity.ProviderSubjectPrefix),
		authNullableTimeArg(identity.VerifiedAt),
		authNullableStringArg(identity.Issuer),
		metaJSON,
		createdAt,
		updatedAt,
	)
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// AuthIdentityUpdate describes selective column updates for auth_identities.
type AuthIdentityUpdate struct {
	UserID                *int64
	ProviderKey           *string
	SetSubject            bool
	SetHashAndPrefixOnly  bool
	ProviderSubject       *string
	ProviderSubjectHash   *string
	ProviderSubjectPrefix *string
	SetPrefixOnly         bool
	VerifiedAt            *time.Time
	Issuer                *string
	SetMetadata           bool
	Metadata              map[string]any
}

// UpdateAuthIdentity updates the specified fields on auth_identities by ID and returns the updated row.
func UpdateAuthIdentity(ctx context.Context, exec AuthIdentitySQLExecutor, id int64, patch AuthIdentityUpdate) (*AuthIdentity, error) {
	sets := make([]string, 0, 8)
	args := make([]any, 0, 9)
	idx := 1

	if patch.UserID != nil {
		sets = append(sets, fmt.Sprintf("user_id = $%d", idx))
		args = append(args, *patch.UserID)
		idx++
	}
	if patch.ProviderKey != nil {
		if *patch.ProviderKey == "" {
			return nil, errors.New("auth identity provider_key must not be empty")
		}
		sets = append(sets, fmt.Sprintf("provider_key = $%d", idx))
		args = append(args, *patch.ProviderKey)
		idx++
	}
	if patch.SetSubject {
		sets = append(sets,
			fmt.Sprintf("provider_subject = $%d", idx),
			fmt.Sprintf("provider_subject_hash = $%d", idx+1),
			fmt.Sprintf("provider_subject_prefix = $%d", idx+2),
		)
		args = append(args,
			authNullableStringArg(patch.ProviderSubject),
			authNullableStringArg(patch.ProviderSubjectHash),
			authNullableStringArg(patch.ProviderSubjectPrefix),
		)
		idx += 3
	} else if patch.SetHashAndPrefixOnly {
		sets = append(sets,
			fmt.Sprintf("provider_subject_hash = $%d", idx),
			fmt.Sprintf("provider_subject_prefix = $%d", idx+1),
		)
		args = append(args,
			authNullableStringArg(patch.ProviderSubjectHash),
			authNullableStringArg(patch.ProviderSubjectPrefix),
		)
		idx += 2
	} else if patch.SetPrefixOnly {
		sets = append(sets, fmt.Sprintf("provider_subject_prefix = $%d", idx))
		args = append(args, authNullableStringArg(patch.ProviderSubjectPrefix))
		idx++
	}
	if patch.VerifiedAt != nil {
		sets = append(sets, fmt.Sprintf("verified_at = $%d", idx))
		args = append(args, patch.VerifiedAt.UTC())
		idx++
	}
	if patch.Issuer != nil {
		sets = append(sets, fmt.Sprintf("issuer = $%d", idx))
		args = append(args, *patch.Issuer)
		idx++
	}
	if patch.SetMetadata {
		metaJSON, err := authMarshalJSONB(patch.Metadata, "auth_identities.metadata")
		if err != nil {
			return nil, err
		}
		sets = append(sets, fmt.Sprintf("metadata = $%d", idx))
		args = append(args, metaJSON)
		idx++
	}
	sets = append(sets, fmt.Sprintf("updated_at = $%d", idx))
	args = append(args, time.Now().UTC())
	idx++

	args = append(args, id)
	query := fmt.Sprintf("UPDATE auth_identities SET %s WHERE id = $%d RETURNING %s", strings.Join(sets, ", "), idx, authIdentityColumns)
	return querySingleAuthIdentity(ctx, exec, query, args...)
}

// UpdateAuthIdentityProviderKeyIfMatches atomically migrates provider_key on a specific identity row
// if it still belongs to userID and has one of legacyKeys.
func UpdateAuthIdentityProviderKeyIfMatches(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	id, userID int64,
	legacyKeys []string,
	newProviderKey string,
) (int64, error) {
	if len(legacyKeys) == 0 {
		return 0, nil
	}
	if newProviderKey == "" {
		return 0, errors.New("auth identity provider_key must not be empty")
	}
	args := make([]any, 0, 4+len(legacyKeys))
	args = append(args, newProviderKey, time.Now().UTC(), id, userID)
	for _, k := range legacyKeys {
		args = append(args, k)
	}
	query := `UPDATE auth_identities SET provider_key = $1, updated_at = $2 WHERE id = $3 AND user_id = $4 AND provider_key IN (` +
		authSQLPlaceholders(5, len(legacyKeys)) + `)`
	return authExecRowsAffected(ctx, exec, query, args...)
}

// DeleteAuthIdentitiesByUserProviderSubject deletes matching auth_identities rows for (userID, providerType, providerKey, subject).
func DeleteAuthIdentitiesByUserProviderSubject(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	userID int64,
	providerType, providerKey string,
	match AuthSubjectMatch,
) (int64, error) {
	subClause, subArgs, _ := authSubjectWhereClause("", "provider_subject_hash", "provider_subject", 4, match)
	args := make([]any, 0, 3+len(subArgs))
	args = append(args, userID, providerType, providerKey)
	args = append(args, subArgs...)
	query := `DELETE FROM auth_identities WHERE user_id = $1 AND provider_type = $2 AND provider_key = $3 AND ` + subClause
	return authExecRowsAffected(ctx, exec, query, args...)
}

// DeleteAuthIdentitiesByIDsForUserProvider deletes specific auth_identities IDs scoped to (userID, providerType, providerKey).
func DeleteAuthIdentitiesByIDsForUserProvider(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	userID int64,
	providerType, providerKey string,
	ids []int64,
) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 3+len(ids))
	args = append(args, userID, providerType, providerKey)
	for _, id := range ids {
		args = append(args, id)
	}
	query := `DELETE FROM auth_identities WHERE user_id = $1 AND provider_type = $2 AND provider_key = $3 AND id IN (` +
		authSQLPlaceholders(4, len(ids)) + `)`
	return authExecRowsAffected(ctx, exec, query, args...)
}

// DeleteAuthIdentitiesByUserID deletes all auth_identities rows owned by userID.
func DeleteAuthIdentitiesByUserID(ctx context.Context, exec AuthIdentitySQLExecutor, userID int64) (int64, error) {
	return authExecRowsAffected(ctx, exec, `DELETE FROM auth_identities WHERE user_id = $1`, userID)
}

// DeleteAuthIdentitiesByUserAndProvider deletes auth_identities rows owned by userID for providerType.
func DeleteAuthIdentitiesByUserAndProvider(ctx context.Context, exec AuthIdentitySQLExecutor, userID int64, providerType string) (int64, error) {
	return authExecRowsAffected(ctx, exec, `DELETE FROM auth_identities WHERE user_id = $1 AND provider_type = $2`, userID, providerType)
}

// --- AuthIdentityChannel SQL helpers ---

const authIdentityChannelColumns = `
	id, identity_id, provider_type, provider_key, channel, channel_app_id,
	channel_subject, channel_subject_hash, channel_subject_prefix,
	metadata, created_at, updated_at`

const authIdentityChannelJoinedColumns = `
	c.id, c.identity_id, c.provider_type, c.provider_key, c.channel, c.channel_app_id,
	c.channel_subject, c.channel_subject_hash, c.channel_subject_prefix,
	c.metadata, c.created_at, c.updated_at,
	ai.id, ai.user_id, ai.provider_type, ai.provider_key,
	ai.provider_subject, ai.provider_subject_hash, ai.provider_subject_prefix,
	ai.verified_at, ai.issuer, ai.metadata, ai.created_at, ai.updated_at`

func scanAuthIdentityChannelRow(rows *stdsql.Rows) (*AuthIdentityChannel, error) {
	var (
		ch          AuthIdentityChannel
		subject     stdsql.NullString
		subjectHash stdsql.NullString
		subjectPref stdsql.NullString
		metadataRaw []byte
	)
	if err := rows.Scan(
		&ch.ID,
		&ch.IdentityID,
		&ch.ProviderType,
		&ch.ProviderKey,
		&ch.Channel,
		&ch.ChannelAppID,
		&subject,
		&subjectHash,
		&subjectPref,
		&metadataRaw,
		&ch.CreatedAt,
		&ch.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if subject.Valid {
		v := subject.String
		ch.ChannelSubject = &v
	}
	if subjectHash.Valid {
		v := strings.TrimSpace(subjectHash.String)
		ch.ChannelSubjectHash = &v
	}
	if subjectPref.Valid {
		v := subjectPref.String
		ch.ChannelSubjectPrefix = &v
	}
	meta, err := authUnmarshalJSONB(metadataRaw, "auth_identity_channels.metadata")
	if err != nil {
		return nil, err
	}
	ch.Metadata = meta
	return &ch, nil
}

func scanAuthIdentityChannelJoinedRow(rows *stdsql.Rows) (*AuthIdentityChannel, error) {
	var (
		ch            AuthIdentityChannel
		chSubject     stdsql.NullString
		chSubjectHash stdsql.NullString
		chSubjectPref stdsql.NullString
		chMetaRaw     []byte

		ident           AuthIdentity
		identID         stdsql.NullInt64
		identUserID     stdsql.NullInt64
		identProvType   stdsql.NullString
		identProvKey    stdsql.NullString
		identSubj       stdsql.NullString
		identSubjHash   stdsql.NullString
		identSubjPref   stdsql.NullString
		identVerifiedAt stdsql.NullTime
		identIssuer     stdsql.NullString
		identMetaRaw    []byte
		identCreatedAt  stdsql.NullTime
		identUpdatedAt  stdsql.NullTime
	)
	if err := rows.Scan(
		&ch.ID,
		&ch.IdentityID,
		&ch.ProviderType,
		&ch.ProviderKey,
		&ch.Channel,
		&ch.ChannelAppID,
		&chSubject,
		&chSubjectHash,
		&chSubjectPref,
		&chMetaRaw,
		&ch.CreatedAt,
		&ch.UpdatedAt,
		&identID,
		&identUserID,
		&identProvType,
		&identProvKey,
		&identSubj,
		&identSubjHash,
		&identSubjPref,
		&identVerifiedAt,
		&identIssuer,
		&identMetaRaw,
		&identCreatedAt,
		&identUpdatedAt,
	); err != nil {
		return nil, err
	}
	if chSubject.Valid {
		v := chSubject.String
		ch.ChannelSubject = &v
	}
	if chSubjectHash.Valid {
		v := strings.TrimSpace(chSubjectHash.String)
		ch.ChannelSubjectHash = &v
	}
	if chSubjectPref.Valid {
		v := chSubjectPref.String
		ch.ChannelSubjectPrefix = &v
	}
	chMeta, err := authUnmarshalJSONB(chMetaRaw, "auth_identity_channels.metadata")
	if err != nil {
		return nil, err
	}
	ch.Metadata = chMeta

	if identID.Valid {
		ident.ID = identID.Int64
		ident.UserID = identUserID.Int64
		ident.ProviderType = identProvType.String
		ident.ProviderKey = identProvKey.String
		if identSubj.Valid {
			v := identSubj.String
			ident.ProviderSubject = &v
		}
		if identSubjHash.Valid {
			v := strings.TrimSpace(identSubjHash.String)
			ident.ProviderSubjectHash = &v
		}
		if identSubjPref.Valid {
			v := identSubjPref.String
			ident.ProviderSubjectPrefix = &v
		}
		if identVerifiedAt.Valid {
			v := identVerifiedAt.Time
			ident.VerifiedAt = &v
		}
		if identIssuer.Valid {
			v := identIssuer.String
			ident.Issuer = &v
		}
		identMeta, err := authUnmarshalJSONB(identMetaRaw, "auth_identities.metadata")
		if err != nil {
			return nil, err
		}
		ident.Metadata = identMeta
		if identCreatedAt.Valid {
			ident.CreatedAt = identCreatedAt.Time
		}
		if identUpdatedAt.Valid {
			ident.UpdatedAt = identUpdatedAt.Time
		}
		ch.Identity = &ident
	}
	return &ch, nil
}

func querySingleAuthIdentityChannel(ctx context.Context, exec AuthIdentitySQLExecutor, query string, args ...any) (ch *AuthIdentityChannel, err error) {
	if exec == nil {
		return nil, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, stdsql.ErrNoRows
	}
	ch, err = scanAuthIdentityChannelRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrAuthIdentityNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return ch, nil
}

// GetAuthIdentityChannelByID loads a single auth_identity_channels row by primary key.
func GetAuthIdentityChannelByID(ctx context.Context, exec AuthIdentitySQLExecutor, id int64) (*AuthIdentityChannel, error) {
	return querySingleAuthIdentityChannel(ctx, exec, `SELECT `+authIdentityChannelColumns+` FROM auth_identity_channels WHERE id = $1`, id)
}

// GetAuthIdentityChannelBySubject loads the unique channel row matching the composite key + subject match.
func GetAuthIdentityChannelBySubject(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	providerType, providerKey, channel, channelAppID string,
	match AuthSubjectMatch,
) (*AuthIdentityChannel, error) {
	subClause, subArgs, _ := authSubjectWhereClause("", "channel_subject_hash", "channel_subject", 5, match)
	args := make([]any, 0, 4+len(subArgs))
	args = append(args, providerType, providerKey, channel, channelAppID)
	args = append(args, subArgs...)
	query := `SELECT ` + authIdentityChannelColumns + ` FROM auth_identity_channels
		WHERE provider_type = $1 AND provider_key = $2 AND channel = $3 AND channel_app_id = $4 AND ` + subClause + ` LIMIT 2`
	return querySingleAuthIdentityChannel(ctx, exec, query, args...)
}

// ListAuthIdentityChannelsWithIdentity loads matching channel rows joined with their parent AuthIdentity.
func ListAuthIdentityChannelsWithIdentity(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	providerType string,
	providerKeys []string,
	channel, channelAppID string,
	match AuthSubjectMatch,
) (records []*AuthIdentityChannel, err error) {
	if exec == nil {
		return nil, errors.New("nil auth identity sql executor")
	}
	if len(providerKeys) == 0 {
		return []*AuthIdentityChannel{}, nil
	}
	args := make([]any, 0, 3+len(providerKeys)+2)
	args = append(args, providerType)
	for _, k := range providerKeys {
		args = append(args, k)
	}
	idx := 2 + len(providerKeys)
	args = append(args, channel, channelAppID)
	chanIdx := idx
	appIdx := idx + 1
	idx += 2
	subClause, subArgs, _ := authSubjectWhereClause("c.", "channel_subject_hash", "channel_subject", idx, match)
	args = append(args, subArgs...)

	query := fmt.Sprintf(`
		SELECT %s
		FROM auth_identity_channels c
		LEFT JOIN auth_identities ai ON ai.id = c.identity_id
		WHERE c.provider_type = $1
		  AND c.provider_key IN (%s)
		  AND c.channel = $%d
		  AND c.channel_app_id = $%d
		  AND %s
		ORDER BY c.id ASC`,
		authIdentityChannelJoinedColumns,
		authSQLPlaceholders(2, len(providerKeys)),
		chanIdx,
		appIdx,
		subClause,
	)
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	records = make([]*AuthIdentityChannel, 0)
	for rows.Next() {
		rec, scanErr := scanAuthIdentityChannelJoinedRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		records = append(records, rec)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

// ListAuthIdentityChannelsByIdentityID loads all channels belonging to identityID ordered by id ASC.
func ListAuthIdentityChannelsByIdentityID(ctx context.Context, exec AuthIdentitySQLExecutor, identityID int64) (records []*AuthIdentityChannel, err error) {
	if exec == nil {
		return nil, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(
		ctx,
		`SELECT `+authIdentityChannelColumns+` FROM auth_identity_channels WHERE identity_id = $1 ORDER BY id ASC`,
		identityID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	records = make([]*AuthIdentityChannel, 0)
	for rows.Next() {
		rec, scanErr := scanAuthIdentityChannelRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		records = append(records, rec)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

// CreateAuthIdentityChannel inserts a row into auth_identity_channels and returns it.
func CreateAuthIdentityChannel(ctx context.Context, exec AuthIdentitySQLExecutor, ch *AuthIdentityChannel) (*AuthIdentityChannel, error) {
	if ch == nil {
		return nil, errors.New("auth identity channel is nil")
	}
	if err := validateAuthIdentityProviderType(ch.ProviderType); err != nil {
		return nil, err
	}
	if ch.ProviderKey == "" || ch.Channel == "" || len(ch.Channel) > 20 || ch.ChannelAppID == "" {
		return nil, errors.New("auth identity channel required fields are invalid")
	}
	now := time.Now().UTC()
	createdAt := ch.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = createdAt.UTC()
	}
	updatedAt := ch.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	} else {
		updatedAt = updatedAt.UTC()
	}
	metaJSON, err := authMarshalJSONB(ch.Metadata, "auth_identity_channels.metadata")
	if err != nil {
		return nil, err
	}
	const query = `
		INSERT INTO auth_identity_channels (
			identity_id, provider_type, provider_key, channel, channel_app_id,
			channel_subject, channel_subject_hash, channel_subject_prefix,
			metadata, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING ` + authIdentityChannelColumns
	return querySingleAuthIdentityChannel(
		ctx, exec, query,
		ch.IdentityID,
		ch.ProviderType,
		ch.ProviderKey,
		ch.Channel,
		ch.ChannelAppID,
		authNullableStringArg(ch.ChannelSubject),
		authNullableStringArg(ch.ChannelSubjectHash),
		authNullableStringArg(ch.ChannelSubjectPrefix),
		metaJSON,
		createdAt,
		updatedAt,
	)
}

// AuthIdentityChannelUpdate describes selective column updates for auth_identity_channels.
type AuthIdentityChannelUpdate struct {
	IdentityID           *int64
	ProviderKey          *string
	SetSubject           bool
	ChannelSubject       *string
	ChannelSubjectHash   *string
	ChannelSubjectPrefix *string
	SetMetadata          bool
	Metadata             map[string]any
}

// UpdateAuthIdentityChannel updates specified columns on auth_identity_channels by ID and returns the updated row.
func UpdateAuthIdentityChannel(ctx context.Context, exec AuthIdentitySQLExecutor, id int64, patch AuthIdentityChannelUpdate) (*AuthIdentityChannel, error) {
	sets := make([]string, 0, 7)
	args := make([]any, 0, 8)
	idx := 1

	if patch.IdentityID != nil {
		sets = append(sets, fmt.Sprintf("identity_id = $%d", idx))
		args = append(args, *patch.IdentityID)
		idx++
	}
	if patch.ProviderKey != nil {
		if *patch.ProviderKey == "" {
			return nil, errors.New("auth identity channel provider_key must not be empty")
		}
		sets = append(sets, fmt.Sprintf("provider_key = $%d", idx))
		args = append(args, *patch.ProviderKey)
		idx++
	}
	if patch.SetSubject {
		sets = append(sets,
			fmt.Sprintf("channel_subject = $%d", idx),
			fmt.Sprintf("channel_subject_hash = $%d", idx+1),
			fmt.Sprintf("channel_subject_prefix = $%d", idx+2),
		)
		args = append(args,
			authNullableStringArg(patch.ChannelSubject),
			authNullableStringArg(patch.ChannelSubjectHash),
			authNullableStringArg(patch.ChannelSubjectPrefix),
		)
		idx += 3
	}
	if patch.SetMetadata {
		metaJSON, err := authMarshalJSONB(patch.Metadata, "auth_identity_channels.metadata")
		if err != nil {
			return nil, err
		}
		sets = append(sets, fmt.Sprintf("metadata = $%d", idx))
		args = append(args, metaJSON)
		idx++
	}
	sets = append(sets, fmt.Sprintf("updated_at = $%d", idx))
	args = append(args, time.Now().UTC())
	idx++

	args = append(args, id)
	query := fmt.Sprintf("UPDATE auth_identity_channels SET %s WHERE id = $%d RETURNING %s", strings.Join(sets, ", "), idx, authIdentityChannelColumns)
	return querySingleAuthIdentityChannel(ctx, exec, query, args...)
}

// UpdateAuthIdentityChannelsProviderKeyForIdentity updates provider_key for matching channels of an identity.
func UpdateAuthIdentityChannelsProviderKeyForIdentity(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	identityID int64,
	providerType string,
	legacyKeys []string,
	newProviderKey string,
) (int64, error) {
	if len(legacyKeys) == 0 {
		return 0, nil
	}
	if newProviderKey == "" {
		return 0, errors.New("auth identity channel provider_key must not be empty")
	}
	args := make([]any, 0, 4+len(legacyKeys))
	args = append(args, newProviderKey, time.Now().UTC(), identityID, providerType)
	for _, k := range legacyKeys {
		args = append(args, k)
	}
	query := `UPDATE auth_identity_channels SET provider_key = $1, updated_at = $2 WHERE identity_id = $3 AND provider_type = $4 AND provider_key IN (` +
		authSQLPlaceholders(5, len(legacyKeys)) + `)`
	return authExecRowsAffected(ctx, exec, query, args...)
}

// DeleteAuthIdentityChannelsByIdentityIDs deletes all channel rows for the given identity IDs.
func DeleteAuthIdentityChannelsByIdentityIDs(ctx context.Context, exec AuthIdentitySQLExecutor, identityIDs []int64) (int64, error) {
	if len(identityIDs) == 0 {
		return 0, nil
	}
	args := make([]any, 0, len(identityIDs))
	for _, id := range identityIDs {
		args = append(args, id)
	}
	query := `DELETE FROM auth_identity_channels WHERE identity_id IN (` + authSQLPlaceholders(1, len(identityIDs)) + `)`
	return authExecRowsAffected(ctx, exec, query, args...)
}

// --- IdentityAdoptionDecision SQL helpers ---

const identityAdoptionDecisionColumns = `
	id, pending_auth_session_id, identity_id, adopt_display_name,
	adopt_avatar, decided_at, created_at, updated_at`

func scanIdentityAdoptionDecisionRow(rows *stdsql.Rows) (*IdentityAdoptionDecision, error) {
	var (
		dec                  IdentityAdoptionDecision
		pendingAuthSessionID stdsql.NullInt64
		identityID           stdsql.NullInt64
	)
	if err := rows.Scan(
		&dec.ID,
		&pendingAuthSessionID,
		&identityID,
		&dec.AdoptDisplayName,
		&dec.AdoptAvatar,
		&dec.DecidedAt,
		&dec.CreatedAt,
		&dec.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if pendingAuthSessionID.Valid {
		dec.PendingAuthSessionID = pendingAuthSessionID.Int64
	}
	if identityID.Valid {
		v := identityID.Int64
		dec.IdentityID = &v
	}
	return &dec, nil
}

func querySingleIdentityAdoptionDecision(ctx context.Context, exec AuthIdentitySQLExecutor, query string, args ...any) (dec *IdentityAdoptionDecision, err error) {
	if exec == nil {
		return nil, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, stdsql.ErrNoRows
	}
	dec, err = scanIdentityAdoptionDecisionRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrAuthIdentityNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return dec, nil
}

// GetIdentityAdoptionDecisionByID loads a single identity_adoption_decisions row by primary key.
func GetIdentityAdoptionDecisionByID(ctx context.Context, exec AuthIdentitySQLExecutor, id int64) (*IdentityAdoptionDecision, error) {
	return querySingleIdentityAdoptionDecision(
		ctx, exec,
		`SELECT `+identityAdoptionDecisionColumns+` FROM identity_adoption_decisions WHERE id = $1`,
		id,
	)
}

// GetIdentityAdoptionDecisionBySessionID loads a single identity_adoption_decisions row by pending_auth_session_id.
func GetIdentityAdoptionDecisionBySessionID(ctx context.Context, exec AuthIdentitySQLExecutor, sessionID int64) (*IdentityAdoptionDecision, error) {
	return querySingleIdentityAdoptionDecision(
		ctx, exec,
		`SELECT `+identityAdoptionDecisionColumns+` FROM identity_adoption_decisions WHERE pending_auth_session_id = $1 LIMIT 2`,
		sessionID,
	)
}

// GetIdentityAdoptionDecisionByIdentityID loads the unique identity_adoption_decisions row by identity_id.
func GetIdentityAdoptionDecisionByIdentityID(ctx context.Context, exec AuthIdentitySQLExecutor, identityID int64) (*IdentityAdoptionDecision, error) {
	return querySingleIdentityAdoptionDecision(
		ctx, exec,
		`SELECT `+identityAdoptionDecisionColumns+` FROM identity_adoption_decisions WHERE identity_id = $1 LIMIT 2`,
		identityID,
	)
}

// CountIdentityAdoptionDecisionsBySessionID counts decisions for a pending_auth_session_id.
func CountIdentityAdoptionDecisionsBySessionID(ctx context.Context, exec AuthIdentitySQLExecutor, sessionID int64) (int, error) {
	return authQueryCount(ctx, exec, `SELECT COUNT(*) FROM identity_adoption_decisions WHERE pending_auth_session_id = $1`, sessionID)
}

// ClearIdentityAdoptionDecisionIdentityIDByIdentityIDs nulls identity_id for rows referencing identityIDs.
func ClearIdentityAdoptionDecisionIdentityIDByIdentityIDs(ctx context.Context, exec AuthIdentitySQLExecutor, identityIDs []int64) (int64, error) {
	if len(identityIDs) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 1+len(identityIDs))
	args = append(args, time.Now().UTC())
	for _, id := range identityIDs {
		args = append(args, id)
	}
	query := `UPDATE identity_adoption_decisions SET identity_id = NULL, updated_at = $1 WHERE identity_id IN (` +
		authSQLPlaceholders(2, len(identityIDs)) + `)`
	return authExecRowsAffected(ctx, exec, query, args...)
}

// ClearIdentityAdoptionDecisionIdentityIDExceptSession nulls identity_id on all decision rows
// referencing identityID except the row belonging to keepSessionID (also clears legacy NULL-session rows).
func ClearIdentityAdoptionDecisionIdentityIDExceptSession(ctx context.Context, exec AuthIdentitySQLExecutor, identityID, keepSessionID int64) (int64, error) {
	const query = `
		UPDATE identity_adoption_decisions
		SET identity_id = NULL, updated_at = $1
		WHERE identity_id = $2
		  AND (pending_auth_session_id IS NULL OR pending_auth_session_id <> $3)`
	return authExecRowsAffected(ctx, exec, query, time.Now().UTC(), identityID, keepSessionID)
}

// ClearIdentityAdoptionDecisionIdentityIDExceptID nulls identity_id on all decision rows
// referencing identityID except keepDecisionID.
func ClearIdentityAdoptionDecisionIdentityIDExceptID(ctx context.Context, exec AuthIdentitySQLExecutor, identityID, keepDecisionID int64) (int64, error) {
	const query = `
		UPDATE identity_adoption_decisions
		SET identity_id = NULL, updated_at = $1
		WHERE identity_id = $2 AND id <> $3`
	return authExecRowsAffected(ctx, exec, query, time.Now().UTC(), identityID, keepDecisionID)
}

// SetIdentityAdoptionDecisionIdentityID links decisionID to identityID.
func SetIdentityAdoptionDecisionIdentityID(ctx context.Context, exec AuthIdentitySQLExecutor, decisionID, identityID int64) (*IdentityAdoptionDecision, error) {
	const query = `
		UPDATE identity_adoption_decisions
		SET identity_id = $1, updated_at = $2
		WHERE id = $3
		RETURNING ` + identityAdoptionDecisionColumns
	return querySingleIdentityAdoptionDecision(ctx, exec, query, identityID, time.Now().UTC(), decisionID)
}

// UpsertIdentityAdoptionDecisionRow performs an atomic INSERT ... ON CONFLICT (pending_auth_session_id) DO UPDATE.
// When identityID is non-nil and >0, identity_id is updated on conflict; otherwise an existing identity_id is preserved.
func UpsertIdentityAdoptionDecisionRow(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	sessionID int64,
	identityID *int64,
	adoptDisplayName bool,
	adoptAvatar bool,
	decidedAt time.Time,
) (*IdentityAdoptionDecision, error) {
	now := time.Now().UTC()
	if decidedAt.IsZero() {
		decidedAt = now
	} else {
		decidedAt = decidedAt.UTC()
	}
	if identityID != nil && *identityID > 0 {
		const query = `
			INSERT INTO identity_adoption_decisions (
				pending_auth_session_id, identity_id, adopt_display_name, adopt_avatar,
				decided_at, created_at, updated_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (pending_auth_session_id) DO UPDATE SET
				identity_id = EXCLUDED.identity_id,
				adopt_display_name = EXCLUDED.adopt_display_name,
				adopt_avatar = EXCLUDED.adopt_avatar,
				updated_at = EXCLUDED.updated_at
			RETURNING ` + identityAdoptionDecisionColumns
		return querySingleIdentityAdoptionDecision(
			ctx, exec, query,
			sessionID, *identityID, adoptDisplayName, adoptAvatar, decidedAt, now, now,
		)
	}
	const query = `
		INSERT INTO identity_adoption_decisions (
			pending_auth_session_id, identity_id, adopt_display_name, adopt_avatar,
			decided_at, created_at, updated_at
		) VALUES ($1, NULL, $2, $3, $4, $5, $6)
		ON CONFLICT (pending_auth_session_id) DO UPDATE SET
			adopt_display_name = EXCLUDED.adopt_display_name,
			adopt_avatar = EXCLUDED.adopt_avatar,
			updated_at = EXCLUDED.updated_at
		RETURNING ` + identityAdoptionDecisionColumns
	return querySingleIdentityAdoptionDecision(
		ctx, exec, query,
		sessionID, adoptDisplayName, adoptAvatar, decidedAt, now, now,
	)
}

// --- PendingAuthSession SQL helpers ---

const pendingAuthSessionColumns = `
	id, session_token, intent, provider_type, provider_key,
	provider_subject, provider_subject_hash, provider_subject_prefix,
	target_user_id, redirect_to, resolved_email, registration_password_hash,
	upstream_identity_claims, local_flow_state, browser_session_key,
	completion_code_hash, completion_code_expires_at,
	email_verified_at, password_verified_at, totp_verified_at,
	expires_at, consumed_at, created_at, updated_at`

func scanPendingAuthSessionRow(rows *stdsql.Rows) (*PendingAuthSession, error) {
	var (
		s                 PendingAuthSession
		subject           stdsql.NullString
		subjectHash       stdsql.NullString
		subjectPref       stdsql.NullString
		targetUserID      stdsql.NullInt64
		upstreamClaimsRaw []byte
		localFlowRaw      []byte
		codeExpiresAt     stdsql.NullTime
		emailVerifiedAt   stdsql.NullTime
		passVerifiedAt    stdsql.NullTime
		totpVerifiedAt    stdsql.NullTime
		consumedAt        stdsql.NullTime
	)
	if err := rows.Scan(
		&s.ID,
		&s.SessionToken,
		&s.Intent,
		&s.ProviderType,
		&s.ProviderKey,
		&subject,
		&subjectHash,
		&subjectPref,
		&targetUserID,
		&s.RedirectTo,
		&s.ResolvedEmail,
		&s.RegistrationPasswordHash,
		&upstreamClaimsRaw,
		&localFlowRaw,
		&s.BrowserSessionKey,
		&s.CompletionCodeHash,
		&codeExpiresAt,
		&emailVerifiedAt,
		&passVerifiedAt,
		&totpVerifiedAt,
		&s.ExpiresAt,
		&consumedAt,
		&s.CreatedAt,
		&s.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if subject.Valid {
		v := subject.String
		s.ProviderSubject = &v
	}
	if subjectHash.Valid {
		v := strings.TrimSpace(subjectHash.String)
		s.ProviderSubjectHash = &v
	}
	if subjectPref.Valid {
		v := subjectPref.String
		s.ProviderSubjectPrefix = &v
	}
	if targetUserID.Valid {
		v := targetUserID.Int64
		s.TargetUserID = &v
	}
	upstreamClaims, err := authUnmarshalJSONB(upstreamClaimsRaw, "pending_auth_sessions.upstream_identity_claims")
	if err != nil {
		return nil, err
	}
	s.UpstreamIdentityClaims = upstreamClaims
	localFlow, err := authUnmarshalJSONB(localFlowRaw, "pending_auth_sessions.local_flow_state")
	if err != nil {
		return nil, err
	}
	s.LocalFlowState = localFlow
	if codeExpiresAt.Valid {
		v := codeExpiresAt.Time
		s.CompletionCodeExpiresAt = &v
	}
	if emailVerifiedAt.Valid {
		v := emailVerifiedAt.Time
		s.EmailVerifiedAt = &v
	}
	if passVerifiedAt.Valid {
		v := passVerifiedAt.Time
		s.PasswordVerifiedAt = &v
	}
	if totpVerifiedAt.Valid {
		v := totpVerifiedAt.Time
		s.TotpVerifiedAt = &v
	}
	if consumedAt.Valid {
		v := consumedAt.Time
		s.ConsumedAt = &v
	}
	return &s, nil
}

func querySinglePendingAuthSession(ctx context.Context, exec AuthIdentitySQLExecutor, query string, args ...any) (s *PendingAuthSession, err error) {
	if exec == nil {
		return nil, errors.New("nil auth identity sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, stdsql.ErrNoRows
	}
	s, err = scanPendingAuthSessionRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrAuthIdentityNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

// GetPendingAuthSessionByID loads a single pending_auth_sessions row by primary key.
func GetPendingAuthSessionByID(ctx context.Context, exec AuthIdentitySQLExecutor, id int64) (*PendingAuthSession, error) {
	return querySinglePendingAuthSession(ctx, exec, `SELECT `+pendingAuthSessionColumns+` FROM pending_auth_sessions WHERE id = $1`, id)
}

// GetPendingAuthSessionByToken loads a single pending_auth_sessions row by session_token.
func GetPendingAuthSessionByToken(ctx context.Context, exec AuthIdentitySQLExecutor, sessionToken string) (*PendingAuthSession, error) {
	return querySinglePendingAuthSession(
		ctx, exec,
		`SELECT `+pendingAuthSessionColumns+` FROM pending_auth_sessions WHERE session_token = $1 LIMIT 2`,
		sessionToken,
	)
}

// GetPendingAuthSessionByCompletionCodeHash loads the unique pending_auth_sessions row by completion_code_hash.
func GetPendingAuthSessionByCompletionCodeHash(ctx context.Context, exec AuthIdentitySQLExecutor, codeHash string) (*PendingAuthSession, error) {
	return querySinglePendingAuthSession(
		ctx, exec,
		`SELECT `+pendingAuthSessionColumns+` FROM pending_auth_sessions WHERE completion_code_hash = $1 LIMIT 2`,
		codeHash,
	)
}

// CreatePendingAuthSession inserts a row into pending_auth_sessions and returns it.
func CreatePendingAuthSession(ctx context.Context, exec AuthIdentitySQLExecutor, session *PendingAuthSession) (*PendingAuthSession, error) {
	if session == nil {
		return nil, errors.New("pending auth session is nil")
	}
	if session.SessionToken == "" || len(session.SessionToken) > 255 {
		return nil, errors.New("pending auth session_token is invalid")
	}
	if err := validatePendingAuthSessionIntent(session.Intent); err != nil {
		return nil, err
	}
	if err := validateAuthIdentityProviderType(session.ProviderType); err != nil {
		return nil, err
	}
	if session.ProviderKey == "" {
		return nil, errors.New("pending auth provider_key must not be empty")
	}
	now := time.Now().UTC()
	createdAt := session.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = createdAt.UTC()
	}
	updatedAt := session.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	} else {
		updatedAt = updatedAt.UTC()
	}
	expiresAt := session.ExpiresAt
	if !expiresAt.IsZero() {
		expiresAt = expiresAt.UTC()
	}
	upstreamJSON, err := authMarshalJSONB(session.UpstreamIdentityClaims, "pending_auth_sessions.upstream_identity_claims")
	if err != nil {
		return nil, err
	}
	localFlowJSON, err := authMarshalJSONB(session.LocalFlowState, "pending_auth_sessions.local_flow_state")
	if err != nil {
		return nil, err
	}

	const query = `
		INSERT INTO pending_auth_sessions (
			session_token, intent, provider_type, provider_key,
			provider_subject, provider_subject_hash, provider_subject_prefix,
			target_user_id, redirect_to, resolved_email, registration_password_hash,
			upstream_identity_claims, local_flow_state, browser_session_key,
			completion_code_hash, completion_code_expires_at,
			email_verified_at, password_verified_at, totp_verified_at,
			expires_at, consumed_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7,
			$8, $9, $10, $11,
			$12, $13, $14,
			$15, $16,
			$17, $18, $19,
			$20, $21, $22, $23
		)
		RETURNING ` + pendingAuthSessionColumns
	return querySinglePendingAuthSession(
		ctx, exec, query,
		session.SessionToken,
		session.Intent,
		session.ProviderType,
		session.ProviderKey,
		authNullableStringArg(session.ProviderSubject),
		authNullableStringArg(session.ProviderSubjectHash),
		authNullableStringArg(session.ProviderSubjectPrefix),
		authNullableInt64Arg(session.TargetUserID),
		session.RedirectTo,
		session.ResolvedEmail,
		session.RegistrationPasswordHash,
		upstreamJSON,
		localFlowJSON,
		session.BrowserSessionKey,
		session.CompletionCodeHash,
		authNullableTimeArg(session.CompletionCodeExpiresAt),
		authNullableTimeArg(session.EmailVerifiedAt),
		authNullableTimeArg(session.PasswordVerifiedAt),
		authNullableTimeArg(session.TotpVerifiedAt),
		expiresAt,
		authNullableTimeArg(session.ConsumedAt),
		createdAt,
		updatedAt,
	)
}

// UpdatePendingAuthSessionCompletionCode sets the one-time completion code hash, expiry,
// and optional browser_session_key on a pending session.
func UpdatePendingAuthSessionCompletionCode(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	id int64,
	codeHash string,
	codeExpiresAt time.Time,
	browserSessionKey *string,
) (*PendingAuthSession, error) {
	now := time.Now().UTC()
	if browserSessionKey != nil {
		const query = `
			UPDATE pending_auth_sessions
			SET completion_code_hash = $1,
			    completion_code_expires_at = $2,
			    browser_session_key = $3,
			    updated_at = $4
			WHERE id = $5
			RETURNING ` + pendingAuthSessionColumns
		return querySinglePendingAuthSession(ctx, exec, query, codeHash, codeExpiresAt.UTC(), *browserSessionKey, now, id)
	}
	const query = `
		UPDATE pending_auth_sessions
		SET completion_code_hash = $1,
		    completion_code_expires_at = $2,
		    updated_at = $3
		WHERE id = $4
		RETURNING ` + pendingAuthSessionColumns
	return querySinglePendingAuthSession(ctx, exec, query, codeHash, codeExpiresAt.UTC(), now, id)
}

// ConsumePendingAuthSessionAtomic atomically marks a pending session consumed if unconsumed,
// unexpired, and (when expectedBrowserSessionKey != "") matching browser_session_key.
// Returns stdsql.ErrNoRows if the precondition did not match.
func ConsumePendingAuthSessionAtomic(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	id int64,
	now time.Time,
	expectedBrowserSessionKey string,
	sanitizedLocalFlowState map[string]any,
) (*PendingAuthSession, error) {
	nowUTC := now.UTC()
	localFlowJSON, err := authMarshalJSONB(sanitizedLocalFlowState, "pending_auth_sessions.local_flow_state")
	if err != nil {
		return nil, err
	}
	if expectedBrowserSessionKey != "" {
		const query = `
			UPDATE pending_auth_sessions
			SET consumed_at = $1,
			    local_flow_state = $2,
			    completion_code_hash = '',
			    completion_code_expires_at = NULL,
			    updated_at = $3
			WHERE id = $4
			  AND consumed_at IS NULL
			  AND expires_at >= $5
			  AND (completion_code_expires_at IS NULL OR completion_code_expires_at >= $6)
			  AND browser_session_key = $7
			RETURNING ` + pendingAuthSessionColumns
		return querySinglePendingAuthSession(ctx, exec, query, nowUTC, localFlowJSON, nowUTC, id, nowUTC, nowUTC, expectedBrowserSessionKey)
	}
	const query = `
		UPDATE pending_auth_sessions
		SET consumed_at = $1,
		    local_flow_state = $2,
		    completion_code_hash = '',
		    completion_code_expires_at = NULL,
		    updated_at = $3
		WHERE id = $4
		  AND consumed_at IS NULL
		  AND expires_at >= $5
		  AND (completion_code_expires_at IS NULL OR completion_code_expires_at >= $6)
		RETURNING ` + pendingAuthSessionColumns
	return querySinglePendingAuthSession(ctx, exec, query, nowUTC, localFlowJSON, nowUTC, id, nowUTC, nowUTC)
}

// ConsumePendingAuthSessionIfUnconsumed atomically consumes a pending session inside a transaction
// gated by WHERE id = $4 AND consumed_at IS NULL. Returns rowsAffected (0 if already consumed).
func ConsumePendingAuthSessionIfUnconsumed(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	id int64,
	now time.Time,
	sanitizedLocalFlowState map[string]any,
) (int64, error) {
	nowUTC := now.UTC()
	localFlowJSON, err := authMarshalJSONB(sanitizedLocalFlowState, "pending_auth_sessions.local_flow_state")
	if err != nil {
		return 0, err
	}
	const query = `
		UPDATE pending_auth_sessions
		SET consumed_at = $1,
		    local_flow_state = $2,
		    completion_code_hash = '',
		    completion_code_expires_at = NULL,
		    updated_at = $3
		WHERE id = $4
		  AND consumed_at IS NULL`
	return authExecRowsAffected(ctx, exec, query, nowUTC, localFlowJSON, nowUTC, id)
}

// UpdatePendingAuthSessionProgress updates intent, resolved_email, target_user_id (set or NULL), and local_flow_state.
func UpdatePendingAuthSessionProgress(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	id int64,
	intent string,
	resolvedEmail string,
	targetUserID *int64,
	localFlowState map[string]any,
) (*PendingAuthSession, error) {
	if err := validatePendingAuthSessionIntent(intent); err != nil {
		return nil, err
	}
	localFlowJSON, err := authMarshalJSONB(localFlowState, "pending_auth_sessions.local_flow_state")
	if err != nil {
		return nil, err
	}
	var targetArg any
	if targetUserID != nil && *targetUserID > 0 {
		targetArg = *targetUserID
	}
	const query = `
		UPDATE pending_auth_sessions
		SET intent = $1,
		    resolved_email = $2,
		    target_user_id = $3,
		    local_flow_state = $4,
		    updated_at = $5
		WHERE id = $6
		RETURNING ` + pendingAuthSessionColumns
	return querySinglePendingAuthSession(ctx, exec, query, intent, resolvedEmail, targetArg, localFlowJSON, time.Now().UTC(), id)
}

// UpdatePendingAuthSessionLocalFlowStateIfUnconsumed atomically updates local_flow_state when consumed_at IS NULL.
func UpdatePendingAuthSessionLocalFlowStateIfUnconsumed(
	ctx context.Context,
	exec AuthIdentitySQLExecutor,
	id int64,
	localFlowState map[string]any,
) (int64, error) {
	localFlowJSON, err := authMarshalJSONB(localFlowState, "pending_auth_sessions.local_flow_state")
	if err != nil {
		return 0, err
	}
	const query = `
		UPDATE pending_auth_sessions
		SET local_flow_state = $1,
		    updated_at = $2
		WHERE id = $3
		  AND consumed_at IS NULL`
	return authExecRowsAffected(ctx, exec, query, localFlowJSON, time.Now().UTC(), id)
}

// AuthIdentitySQLiteSchemaDDL creates the 4 auth-identity tables and their indexes for SQLite tests.
// Matches PostgreSQL migrations 108/135/136/329 including CHECK constraints, FK ON DELETE actions,
// and both plaintext + keyed-hash unique indexes.
const AuthIdentitySQLiteSchemaDDL = `
CREATE TABLE IF NOT EXISTS auth_identities (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	provider_type TEXT NOT NULL CHECK (provider_type IN ('email', 'github', 'google', 'linuxdo', 'oidc', 'wechat', 'dingtalk')),
	provider_key TEXT NOT NULL CHECK (provider_key <> ''),
	provider_subject TEXT NULL,
	provider_subject_hash TEXT NULL,
	provider_subject_prefix TEXT NULL,
	verified_at TIMESTAMP NULL,
	issuer TEXT NULL,
	metadata TEXT NOT NULL DEFAULT '{}',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS authidentity_provider_type_provider_key_provider_subject
	ON auth_identities (provider_type, provider_key, provider_subject);
CREATE UNIQUE INDEX IF NOT EXISTS authidentity_provider_type_provider_key_provider_subject_hash
	ON auth_identities (provider_type, provider_key, provider_subject_hash);
CREATE INDEX IF NOT EXISTS authidentity_provider_type_provider_subject_hash
	ON auth_identities (provider_type, provider_subject_hash);
CREATE INDEX IF NOT EXISTS authidentity_user_id
	ON auth_identities (user_id);
CREATE INDEX IF NOT EXISTS authidentity_user_id_provider_type
	ON auth_identities (user_id, provider_type);

CREATE TABLE IF NOT EXISTS auth_identity_channels (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	identity_id INTEGER NOT NULL REFERENCES auth_identities(id) ON DELETE CASCADE,
	provider_type TEXT NOT NULL CHECK (provider_type IN ('email', 'github', 'google', 'linuxdo', 'oidc', 'wechat', 'dingtalk')),
	provider_key TEXT NOT NULL CHECK (provider_key <> ''),
	channel TEXT NOT NULL CHECK (channel <> ''),
	channel_app_id TEXT NOT NULL CHECK (channel_app_id <> ''),
	channel_subject TEXT NULL,
	channel_subject_hash TEXT NULL,
	channel_subject_prefix TEXT NULL,
	metadata TEXT NOT NULL DEFAULT '{}',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS authidentitychannel_provider_type_provider_key_channel_channel_app_id_channel_subject
	ON auth_identity_channels (provider_type, provider_key, channel, channel_app_id, channel_subject);
CREATE UNIQUE INDEX IF NOT EXISTS authidentitychannel_provider_type_provider_key_channel_channel_app_id_channel_subject_hash
	ON auth_identity_channels (provider_type, provider_key, channel, channel_app_id, channel_subject_hash);
CREATE INDEX IF NOT EXISTS authidentitychannel_provider_type_channel_subject_hash
	ON auth_identity_channels (provider_type, channel_subject_hash);
CREATE INDEX IF NOT EXISTS authidentitychannel_identity_id
	ON auth_identity_channels (identity_id);

CREATE TABLE IF NOT EXISTS pending_auth_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_token TEXT NOT NULL CHECK (session_token <> ''),
	intent TEXT NOT NULL CHECK (intent IN ('login', 'bind_current_user', 'adopt_existing_user_by_email')),
	provider_type TEXT NOT NULL CHECK (provider_type IN ('email', 'github', 'google', 'linuxdo', 'oidc', 'wechat', 'dingtalk')),
	provider_key TEXT NOT NULL CHECK (provider_key <> ''),
	provider_subject TEXT NULL,
	provider_subject_hash TEXT NULL,
	provider_subject_prefix TEXT NULL,
	target_user_id INTEGER NULL REFERENCES users(id) ON DELETE SET NULL,
	redirect_to TEXT NOT NULL DEFAULT '',
	resolved_email TEXT NOT NULL DEFAULT '',
	registration_password_hash TEXT NOT NULL DEFAULT '',
	upstream_identity_claims TEXT NOT NULL DEFAULT '{}',
	local_flow_state TEXT NOT NULL DEFAULT '{}',
	browser_session_key TEXT NOT NULL DEFAULT '',
	completion_code_hash TEXT NOT NULL DEFAULT '',
	completion_code_expires_at TIMESTAMP NULL,
	email_verified_at TIMESTAMP NULL,
	password_verified_at TIMESTAMP NULL,
	totp_verified_at TIMESTAMP NULL,
	expires_at TIMESTAMP NOT NULL,
	consumed_at TIMESTAMP NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS pendingauthsession_session_token
	ON pending_auth_sessions (session_token);
CREATE INDEX IF NOT EXISTS pendingauthsession_target_user_id
	ON pending_auth_sessions (target_user_id);
CREATE INDEX IF NOT EXISTS pendingauthsession_expires_at
	ON pending_auth_sessions (expires_at);
CREATE INDEX IF NOT EXISTS pendingauthsession_provider_type_provider_key_provider_subject
	ON pending_auth_sessions (provider_type, provider_key, provider_subject);
CREATE INDEX IF NOT EXISTS pendingauthsession_provider_type_provider_key_provider_subject_hash
	ON pending_auth_sessions (provider_type, provider_key, provider_subject_hash);
CREATE INDEX IF NOT EXISTS pendingauthsession_completion_code_hash
	ON pending_auth_sessions (completion_code_hash);

CREATE TABLE IF NOT EXISTS identity_adoption_decisions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pending_auth_session_id INTEGER NOT NULL REFERENCES pending_auth_sessions(id) ON DELETE CASCADE,
	identity_id INTEGER NULL REFERENCES auth_identities(id) ON DELETE SET NULL,
	adopt_display_name BOOLEAN NOT NULL DEFAULT FALSE,
	adopt_avatar BOOLEAN NOT NULL DEFAULT FALSE,
	decided_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS identityadoptiondecision_pending_auth_session_id
	ON identity_adoption_decisions (pending_auth_session_id);
CREATE INDEX IF NOT EXISTS identityadoptiondecision_identity_id
	ON identity_adoption_decisions (identity_id);
`

// EnsureAuthIdentitySQLiteTables ensures auth_identities, auth_identity_channels,
// pending_auth_sessions, and identity_adoption_decisions exist on a SQLite connection/client.
func EnsureAuthIdentitySQLiteTables(ctx context.Context, exec AuthIdentitySQLExecutor) error {
	if exec == nil {
		return errors.New("nil auth identity sql executor")
	}
	_, err := exec.ExecContext(ctx, AuthIdentitySQLiteSchemaDDL)
	return err
}
