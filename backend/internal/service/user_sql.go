package service

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/shopspring/decimal"
)

// ErrUserSQLNotSingular is returned when a singular user query matches more than one row.
var ErrUserSQLNotSingular = errors.New("user sql query returned more than one row")

// UserSQLExecutor is satisfied by *ent.Client, tx.Client(), *ent.Tx, *sql.DB, and *sql.Tx.
type UserSQLExecutor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*stdsql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (stdsql.Result, error)
}

// IsUserSQLNotFound reports whether err represents a missing user row.
func IsUserSQLNotFound(err error) bool {
	return err != nil && (errors.Is(err, stdsql.ErrNoRows) || dbent.IsNotFound(err))
}

// UserPtr returns a pointer to a copy of v. Useful for populating optional User fields.
func UserPtr[T any](v T) *T {
	return &v
}

var validUserSignupSources = map[string]struct{}{
	"email":    {},
	"linuxdo":  {},
	"wechat":   {},
	"oidc":     {},
	"github":   {},
	"google":   {},
	"dingtalk": {},
}

// ValidateUserSignupSource checks that value is a supported signup_source enum value.
func ValidateUserSignupSource(value string) error {
	if _, ok := validUserSignupSources[value]; ok {
		return nil
	}
	return fmt.Errorf("signup_source must be one of email, linuxdo, wechat, oidc, github, google, dingtalk")
}

// UserSQLColumns lists all columns of the users table in canonical scan order.
const UserSQLColumns = `
	id, created_at, updated_at, deleted_at,
	email, password_hash, role, balance, frozen_balance, concurrency, status,
	username, notes,
	totp_secret_encrypted, totp_enabled, totp_enabled_at,
	signup_source, last_login_at, last_active_at,
	restrict_public_groups,
	balance_notify_enabled, balance_notify_threshold_type, balance_notify_threshold,
	balance_notify_extra_emails, balance_notify_primary_email_disabled,
	total_recharged, rpm_limit,
	subsite_id, subsite_bound_at, subsite_pre_migration_balance,
	balance_disabled`

const userSQLAuthProjectionColumns = `
	id, email, username, status, role, balance, concurrency,
	balance_notify_enabled, restrict_public_groups,
	balance_notify_threshold_type, balance_notify_threshold,
	balance_notify_extra_emails, balance_notify_primary_email_disabled,
	total_recharged, signup_source, last_login_at, last_active_at,
	rpm_limit, subsite_id, balance_disabled`

const userSQLBatchSize = 1000

func userSQLSoftDeleteClause(ctx context.Context, colPrefix string) string {
	if mixins.IsSkipSoftDelete(ctx) {
		return ""
	}
	return colPrefix + "deleted_at IS NULL"
}

func userSQLPlaceholders(start, count int) string {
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

func userUniquePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func userNullStringArg(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func userNullInt64Arg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func userNullFloat64Arg(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func userNullTimeArg(v *time.Time) any {
	if v == nil {
		return nil
	}
	return *v
}

// ScanUserRow scans one row selected with UserSQLColumns into *User.
func ScanUserRow(rows *stdsql.Rows) (*User, error) {
	var (
		u                     User
		deletedAt             stdsql.NullTime
		totpSecretEncrypted   stdsql.NullString
		totpEnabledAt         stdsql.NullTime
		lastLoginAt           stdsql.NullTime
		lastActiveAt          stdsql.NullTime
		balanceNotifyThresh   stdsql.NullFloat64
		balanceNotifyExtraRaw stdsql.NullString
		subsiteID             stdsql.NullInt64
		subsiteBoundAt        stdsql.NullTime
	)
	if err := rows.Scan(
		&u.ID, &u.CreatedAt, &u.UpdatedAt, &deletedAt,
		&u.Email, &u.PasswordHash, &u.Role, &u.Balance, &u.FrozenBalance, &u.Concurrency, &u.Status,
		&u.Username, &u.Notes,
		&totpSecretEncrypted, &u.TotpEnabled, &totpEnabledAt,
		&u.SignupSource, &lastLoginAt, &lastActiveAt,
		&u.RestrictPublicGroups,
		&u.BalanceNotifyEnabled, &u.BalanceNotifyThresholdType, &balanceNotifyThresh,
		&balanceNotifyExtraRaw, &u.BalanceNotifyPrimaryEmailDisabled,
		&u.TotalRecharged, &u.RPMLimit,
		&subsiteID, &subsiteBoundAt, &u.SubsitePreMigrationBalance,
		&u.BalanceDisabled,
	); err != nil {
		return nil, err
	}
	if deletedAt.Valid {
		t := deletedAt.Time
		u.DeletedAt = &t
	}
	if totpSecretEncrypted.Valid {
		s := totpSecretEncrypted.String
		u.TotpSecretEncrypted = &s
	}
	if totpEnabledAt.Valid {
		t := totpEnabledAt.Time
		u.TotpEnabledAt = &t
	}
	if lastLoginAt.Valid {
		t := lastLoginAt.Time
		u.LastLoginAt = &t
	}
	if lastActiveAt.Valid {
		t := lastActiveAt.Time
		u.LastActiveAt = &t
	}
	if balanceNotifyThresh.Valid {
		f := balanceNotifyThresh.Float64
		u.BalanceNotifyThreshold = &f
	}
	if balanceNotifyExtraRaw.Valid && balanceNotifyExtraRaw.String != "" && balanceNotifyExtraRaw.String != "[]" {
		u.BalanceNotifyExtraEmails = ParseNotifyEmails(balanceNotifyExtraRaw.String)
	}
	if subsiteID.Valid {
		id := subsiteID.Int64
		u.SubsiteID = &id
	}
	if subsiteBoundAt.Valid {
		t := subsiteBoundAt.Time
		u.SubsiteBoundAt = &t
	}
	return &u, nil
}

// QueryUsersSQL executes a query selecting UserSQLColumns and scans all returned rows.
func QueryUsersSQL(ctx context.Context, exec UserSQLExecutor, query string, args ...any) (out []*User, err error) {
	if exec == nil {
		return nil, errors.New("nil user sql executor")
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
	out = make([]*User, 0)
	for rows.Next() {
		u, scanErr := ScanUserRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, u)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// QueryUserOnlySQL executes a query selecting UserSQLColumns and expects exactly one row.
// Returns sql.ErrNoRows if 0 rows match, or ErrUserSQLNotSingular if >1 rows match.
func QueryUserOnlySQL(ctx context.Context, exec UserSQLExecutor, query string, args ...any) (out *User, err error) {
	if exec == nil {
		return nil, errors.New("nil user sql executor")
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
	out, err = ScanUserRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrUserSQLNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetUserByIDSQL fetches a user by primary key, honoring mixins.IsSkipSoftDelete(ctx).
// Returns sql.ErrNoRows when not found.
func GetUserByIDSQL(ctx context.Context, exec UserSQLExecutor, id int64) (*User, error) {
	query := `SELECT ` + UserSQLColumns + ` FROM users WHERE id = $1`
	if sd := userSQLSoftDeleteClause(ctx, ""); sd != "" {
		query += ` AND ` + sd
	}
	return QueryUserOnlySQL(ctx, exec, query, id)
}

// ListUsersByIDsSQL batch-fetches users by IDs, honoring mixins.IsSkipSoftDelete(ctx).
func ListUsersByIDsSQL(ctx context.Context, exec UserSQLExecutor, ids []int64) (map[int64]*User, error) {
	out := make(map[int64]*User)
	uniqueIDs := userUniquePositiveIDs(ids)
	if len(uniqueIDs) == 0 || exec == nil {
		return out, nil
	}
	sd := userSQLSoftDeleteClause(ctx, "")
	for start := 0; start < len(uniqueIDs); start += userSQLBatchSize {
		end := min(start+userSQLBatchSize, len(uniqueIDs))
		chunk := uniqueIDs[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		query := `SELECT ` + UserSQLColumns + ` FROM users WHERE id IN (` + userSQLPlaceholders(1, len(chunk)) + `)`
		if sd != "" {
			query += ` AND ` + sd
		}
		list, err := QueryUsersSQL(ctx, exec, query, args...)
		if err != nil {
			return nil, err
		}
		for _, u := range list {
			out[u.ID] = u
		}
	}
	return out, nil
}

// ListUsersByIDsCompactSQL batch-fetches minimal user fields (id, email, username, balance, subsite_id, deleted_at),
// honoring mixins.IsSkipSoftDelete(ctx).
func ListUsersByIDsCompactSQL(ctx context.Context, exec UserSQLExecutor, ids []int64) (out map[int64]*User, err error) {
	out = make(map[int64]*User)
	uniqueIDs := userUniquePositiveIDs(ids)
	if len(uniqueIDs) == 0 || exec == nil {
		return out, nil
	}
	sd := userSQLSoftDeleteClause(ctx, "")
	for start := 0; start < len(uniqueIDs); start += userSQLBatchSize {
		end := min(start+userSQLBatchSize, len(uniqueIDs))
		chunk := uniqueIDs[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		query := `SELECT id, email, username, balance, subsite_id, deleted_at FROM users WHERE id IN (` + userSQLPlaceholders(1, len(chunk)) + `)`
		if sd != "" {
			query += ` AND ` + sd
		}
		rows, qErr := exec.QueryContext(ctx, query, args...)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var (
				u         User
				subsiteID stdsql.NullInt64
				deletedAt stdsql.NullTime
			)
			if scanErr := rows.Scan(&u.ID, &u.Email, &u.Username, &u.Balance, &subsiteID, &deletedAt); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			if subsiteID.Valid {
				sid := subsiteID.Int64
				u.SubsiteID = &sid
			}
			if deletedAt.Valid {
				t := deletedAt.Time
				u.DeletedAt = &t
			}
			out[u.ID] = &u
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return nil, closeErr
		}
	}
	return out, nil
}

// ListUsersByIDsAuthProjectionSQL batch-fetches the auth-projection subset of user columns
// for API key authentication paths, honoring mixins.IsSkipSoftDelete(ctx).
func ListUsersByIDsAuthProjectionSQL(ctx context.Context, exec UserSQLExecutor, ids []int64) (out map[int64]*User, err error) {
	out = make(map[int64]*User)
	uniqueIDs := userUniquePositiveIDs(ids)
	if len(uniqueIDs) == 0 || exec == nil {
		return out, nil
	}
	sd := userSQLSoftDeleteClause(ctx, "")
	for start := 0; start < len(uniqueIDs); start += userSQLBatchSize {
		end := min(start+userSQLBatchSize, len(uniqueIDs))
		chunk := uniqueIDs[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		query := `SELECT ` + userSQLAuthProjectionColumns + ` FROM users WHERE id IN (` + userSQLPlaceholders(1, len(chunk)) + `)`
		if sd != "" {
			query += ` AND ` + sd
		}
		rows, qErr := exec.QueryContext(ctx, query, args...)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var (
				u                     User
				balanceNotifyThresh   stdsql.NullFloat64
				balanceNotifyExtraRaw stdsql.NullString
				lastLoginAt           stdsql.NullTime
				lastActiveAt          stdsql.NullTime
				subsiteID             stdsql.NullInt64
			)
			if scanErr := rows.Scan(
				&u.ID, &u.Email, &u.Username, &u.Status, &u.Role, &u.Balance, &u.Concurrency,
				&u.BalanceNotifyEnabled, &u.RestrictPublicGroups,
				&u.BalanceNotifyThresholdType, &balanceNotifyThresh,
				&balanceNotifyExtraRaw, &u.BalanceNotifyPrimaryEmailDisabled,
				&u.TotalRecharged, &u.SignupSource, &lastLoginAt, &lastActiveAt,
				&u.RPMLimit, &subsiteID, &u.BalanceDisabled,
			); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			if balanceNotifyThresh.Valid {
				f := balanceNotifyThresh.Float64
				u.BalanceNotifyThreshold = &f
			}
			if balanceNotifyExtraRaw.Valid && balanceNotifyExtraRaw.String != "" && balanceNotifyExtraRaw.String != "[]" {
				u.BalanceNotifyExtraEmails = ParseNotifyEmails(balanceNotifyExtraRaw.String)
			}
			if lastLoginAt.Valid {
				t := lastLoginAt.Time
				u.LastLoginAt = &t
			}
			if lastActiveAt.Valid {
				t := lastActiveAt.Time
				u.LastActiveAt = &t
			}
			if subsiteID.Valid {
				id := subsiteID.Int64
				u.SubsiteID = &id
			}
			out[u.ID] = &u
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return nil, closeErr
		}
	}
	return out, nil
}

// FindUsersByNormalizedEmailSQL finds users matching LOWER(TRIM(email)) = LOWER(TRIM($1))
// (or exact email = $1 when blank), ordered by id ASC and honoring mixins.IsSkipSoftDelete(ctx).
func FindUsersByNormalizedEmailSQL(ctx context.Context, exec UserSQLExecutor, email string) ([]*User, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	var (
		where string
		arg   string
	)
	if normalized == "" {
		where = `email = $1`
		arg = email
	} else {
		where = `LOWER(TRIM(email)) = $1`
		arg = normalized
	}
	if sd := userSQLSoftDeleteClause(ctx, ""); sd != "" {
		where += ` AND ` + sd
	}
	query := `SELECT ` + UserSQLColumns + ` FROM users WHERE ` + where + ` ORDER BY id ASC`
	return QueryUsersSQL(ctx, exec, query, arg)
}

var (
	userCreateHookMu sync.RWMutex
	userCreateHook   func(ctx context.Context, u *User) error
)

// SetUserCreateHookForTest installs an optional hook invoked immediately before
// inserting a row into users. Returns a restore function suitable for t.Cleanup.
func SetUserCreateHookForTest(fn func(ctx context.Context, u *User) error) func() {
	userCreateHookMu.Lock()
	prev := userCreateHook
	userCreateHook = fn
	userCreateHookMu.Unlock()
	return func() {
		userCreateHookMu.Lock()
		userCreateHook = prev
		userCreateHookMu.Unlock()
	}
}

func runUserCreateHook(ctx context.Context, u *User) error {
	userCreateHookMu.RLock()
	fn := userCreateHook
	userCreateHookMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(ctx, u)
}

// InsertUserRowSQL inserts a user row using the exact field values on in (matching
// userRepository.Create semantics where Role/Status/Concurrency are written verbatim
// and unset schema-default columns use schema defaults).
func InsertUserRowSQL(ctx context.Context, exec UserSQLExecutor, in *User) (*User, error) {
	return insertUserSQL(ctx, exec, in, false)
}

// CreateUserSQL inserts a user row applying baseline schema defaults for unset fields
// (Role="user", Status="active", Concurrency=5 when 0, SignupSource="email",
// BalanceNotifyEnabled=true, BalanceNotifyThresholdType="fixed").
func CreateUserSQL(ctx context.Context, exec UserSQLExecutor, in *User) (*User, error) {
	return insertUserSQL(ctx, exec, in, true)
}

func insertUserSQL(ctx context.Context, exec UserSQLExecutor, in *User, applyDefaults bool) (out *User, err error) {
	if exec == nil {
		return nil, errors.New("nil user sql executor")
	}
	if in == nil {
		return nil, errors.New("nil user input")
	}
	if err := runUserCreateHook(ctx, in); err != nil {
		return nil, err
	}
	if in.Email == "" {
		return nil, errors.New("user email cannot be empty")
	}
	if len(in.Email) > 255 {
		return nil, errors.New("user email exceeds 255 bytes")
	}
	if in.PasswordHash == "" {
		return nil, errors.New("user password_hash cannot be empty")
	}
	if len(in.PasswordHash) > 255 {
		return nil, errors.New("user password_hash exceeds 255 bytes")
	}

	now := time.Now().UTC()
	createdAt := in.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := in.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}

	role := in.Role
	status := in.Status
	concurrency := in.Concurrency
	signupSource := in.SignupSource
	if signupSource == "" {
		signupSource = "email"
	}
	if err := ValidateUserSignupSource(signupSource); err != nil {
		return nil, err
	}
	balanceNotifyEnabled := true
	balanceNotifyThresholdType := in.BalanceNotifyThresholdType
	if balanceNotifyThresholdType == "" {
		balanceNotifyThresholdType = "fixed"
	}
	extraEmailsJSON := "[]"
	if len(in.BalanceNotifyExtraEmails) > 0 {
		extraEmailsJSON = MarshalNotifyEmails(in.BalanceNotifyExtraEmails)
	}

	if applyDefaults {
		if role == "" {
			role = RoleUser
		}
		if status == "" {
			status = StatusActive
		}
		if concurrency == 0 {
			concurrency = 5
		}
	}

	const query = `
INSERT INTO users (
	created_at, updated_at, deleted_at,
	email, password_hash, role, balance, frozen_balance, concurrency, status,
	username, notes,
	totp_secret_encrypted, totp_enabled, totp_enabled_at,
	signup_source, last_login_at, last_active_at,
	restrict_public_groups,
	balance_notify_enabled, balance_notify_threshold_type, balance_notify_threshold,
	balance_notify_extra_emails, balance_notify_primary_email_disabled,
	total_recharged, rpm_limit,
	subsite_id, subsite_bound_at, subsite_pre_migration_balance,
	balance_disabled
) VALUES (
	$1, $2, $3,
	$4, $5, $6, $7, $8, $9, $10,
	$11, $12,
	$13, $14, $15,
	$16, $17, $18,
	$19,
	$20, $21, $22,
	$23, $24,
	$25, $26,
	$27, $28, $29,
	$30
) RETURNING id`

	rows, err := exec.QueryContext(ctx, query,
		createdAt, updatedAt, userNullTimeArg(in.DeletedAt),
		in.Email, in.PasswordHash, role, in.Balance, in.FrozenBalance, concurrency, status,
		in.Username, in.Notes,
		userNullStringArg(in.TotpSecretEncrypted), in.TotpEnabled, userNullTimeArg(in.TotpEnabledAt),
		signupSource, userNullTimeArg(in.LastLoginAt), userNullTimeArg(in.LastActiveAt),
		in.RestrictPublicGroups,
		balanceNotifyEnabled, balanceNotifyThresholdType, userNullFloat64Arg(in.BalanceNotifyThreshold),
		extraEmailsJSON, in.BalanceNotifyPrimaryEmailDisabled,
		in.TotalRecharged, in.RPMLimit,
		userNullInt64Arg(in.SubsiteID), userNullTimeArg(in.SubsiteBoundAt), in.SubsitePreMigrationBalance,
		in.BalanceDisabled,
	)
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
	var id int64
	if err = rows.Scan(&id); err != nil {
		return nil, err
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	cp := *in
	cp.ID = id
	cp.CreatedAt = createdAt
	cp.UpdatedAt = updatedAt
	cp.Role = role
	cp.Status = status
	cp.Concurrency = concurrency
	cp.SignupSource = signupSource
	cp.BalanceNotifyEnabled = balanceNotifyEnabled
	cp.BalanceNotifyThresholdType = balanceNotifyThresholdType
	return &cp, nil
}

// UpdateUserUsernameSQL updates a user's username by ID.
func UpdateUserUsernameSQL(ctx context.Context, exec UserSQLExecutor, userID int64, username string) error {
	if exec == nil {
		return errors.New("nil user sql executor")
	}
	res, err := exec.ExecContext(ctx,
		`UPDATE users SET username = $1, updated_at = $2 WHERE id = $3`,
		username, time.Now().UTC(), userID,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return dbent.NewNotFoundError("user")
	}
	return nil
}

// UpdateUserSignupSourceSQL validates and updates a user's signup_source by ID.
func UpdateUserSignupSourceSQL(ctx context.Context, exec UserSQLExecutor, userID int64, signupSource string) error {
	if exec == nil {
		return errors.New("nil user sql executor")
	}
	if err := ValidateUserSignupSource(signupSource); err != nil {
		return err
	}
	res, err := exec.ExecContext(ctx,
		`UPDATE users SET signup_source = $1, updated_at = $2 WHERE id = $3`,
		signupSource, time.Now().UTC(), userID,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return dbent.NewNotFoundError("user")
	}
	return nil
}

// TouchUserLoginSQL updates last_login_at and last_active_at for userID.
func TouchUserLoginSQL(ctx context.Context, exec UserSQLExecutor, userID int64, now time.Time) error {
	if exec == nil {
		return errors.New("nil user sql executor")
	}
	ts := now.UTC()
	res, err := exec.ExecContext(ctx,
		`UPDATE users SET last_login_at = $1, last_active_at = $2, updated_at = $3 WHERE id = $4`,
		ts, ts, ts, userID,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return dbent.NewNotFoundError("user")
	}
	return nil
}

// AddUserBalanceSQL atomically adds delta to users.balance (and optionally total_recharged).
func AddUserBalanceSQL(ctx context.Context, exec UserSQLExecutor, userID int64, delta float64, addTotalRecharged bool) (int64, error) {
	if exec == nil {
		return 0, errors.New("nil user sql executor")
	}
	now := time.Now().UTC()
	var (
		res stdsql.Result
		err error
	)
	if addTotalRecharged {
		res, err = exec.ExecContext(ctx,
			`UPDATE users SET balance = balance + $1, total_recharged = total_recharged + $2, updated_at = $3 WHERE id = $4`,
			delta, delta, now, userID,
		)
	} else {
		res, err = exec.ExecContext(ctx,
			`UPDATE users SET balance = balance + $1, updated_at = $2 WHERE id = $3`,
			delta, now, userID,
		)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// AddUserBalanceDecimalSQL atomically adds an exact decimal delta (formatted at
// 8 fractional digits and cast to SQL numeric) to users.balance (and optionally
// total_recharged).
func AddUserBalanceDecimalSQL(ctx context.Context, exec UserSQLExecutor, userID int64, delta decimal.Decimal, addTotalRecharged bool) (int64, error) {
	if exec == nil {
		return 0, errors.New("nil user sql executor")
	}
	now := time.Now().UTC()
	deltaStr := delta.StringFixed(8)
	var (
		res stdsql.Result
		err error
	)
	if addTotalRecharged {
		res, err = exec.ExecContext(ctx,
			`UPDATE users SET balance = balance + CAST($1 AS numeric), total_recharged = total_recharged + CAST($2 AS numeric), updated_at = $3 WHERE id = $4`,
			deltaStr, deltaStr, now, userID,
		)
	} else {
		res, err = exec.ExecContext(ctx,
			`UPDATE users SET balance = balance + CAST($1 AS numeric), updated_at = $2 WHERE id = $3`,
			deltaStr, now, userID,
		)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// AddUserConcurrencySQL atomically adds delta to users.concurrency.
func AddUserConcurrencySQL(ctx context.Context, exec UserSQLExecutor, userID int64, delta int) (int64, error) {
	if exec == nil {
		return 0, errors.New("nil user sql executor")
	}
	res, err := exec.ExecContext(ctx,
		`UPDATE users SET concurrency = concurrency + $1, updated_at = $2 WHERE id = $3`,
		delta, time.Now().UTC(), userID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SoftDeleteUserByIDSQL soft-deletes a user by ID, or physically deletes when
// mixins.IsSkipSoftDelete(ctx) is true. Returns the number of affected rows.
func SoftDeleteUserByIDSQL(ctx context.Context, exec UserSQLExecutor, userID int64) (int64, error) {
	if exec == nil {
		return 0, errors.New("nil user sql executor")
	}
	if mixins.IsSkipSoftDelete(ctx) {
		res, err := exec.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, userID)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	now := time.Now().UTC()
	res, err := exec.ExecContext(ctx,
		`UPDATE users SET deleted_at = $1, updated_at = $2 WHERE id = $3 AND deleted_at IS NULL`,
		now, now, userID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GetUserByExactEmailSQL fetches a single user matching exact email, honoring
// mixins.IsSkipSoftDelete(ctx).
func GetUserByExactEmailSQL(ctx context.Context, exec UserSQLExecutor, email string) (*User, error) {
	query := `SELECT ` + UserSQLColumns + ` FROM users WHERE email = $1`
	if sd := userSQLSoftDeleteClause(ctx, ""); sd != "" {
		query += ` AND ` + sd
	}
	return QueryUserOnlySQL(ctx, exec, query, email)
}

// GetOnlyUserSQL fetches the sole user row, honoring mixins.IsSkipSoftDelete(ctx).
func GetOnlyUserSQL(ctx context.Context, exec UserSQLExecutor) (*User, error) {
	query := `SELECT ` + UserSQLColumns + ` FROM users`
	if sd := userSQLSoftDeleteClause(ctx, ""); sd != "" {
		query += ` WHERE ` + sd
	}
	return QueryUserOnlySQL(ctx, exec, query)
}

// ListAllUsersSQL returns all user rows ordered by id ASC, honoring mixins.IsSkipSoftDelete(ctx).
func ListAllUsersSQL(ctx context.Context, exec UserSQLExecutor) ([]*User, error) {
	query := `SELECT ` + UserSQLColumns + ` FROM users`
	if sd := userSQLSoftDeleteClause(ctx, ""); sd != "" {
		query += ` WHERE ` + sd
	}
	query += ` ORDER BY id ASC`
	return QueryUsersSQL(ctx, exec, query)
}

// CountUsersSQL counts users, honoring mixins.IsSkipSoftDelete(ctx).
func CountUsersSQL(ctx context.Context, exec UserSQLExecutor) (int, error) {
	query := `SELECT COUNT(*) FROM users`
	if sd := userSQLSoftDeleteClause(ctx, ""); sd != "" {
		query += ` WHERE ` + sd
	}
	return queryUserCountSQL(ctx, exec, query)
}

// CountUsersByEmailSQL counts users matching exact email, honoring mixins.IsSkipSoftDelete(ctx).
func CountUsersByEmailSQL(ctx context.Context, exec UserSQLExecutor, email string) (int, error) {
	query := `SELECT COUNT(*) FROM users WHERE email = $1`
	if sd := userSQLSoftDeleteClause(ctx, ""); sd != "" {
		query += ` AND ` + sd
	}
	return queryUserCountSQL(ctx, exec, query, email)
}

func queryUserCountSQL(ctx context.Context, exec UserSQLExecutor, query string, args ...any) (count int, err error) {
	if exec == nil {
		return 0, errors.New("nil user sql executor")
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
		if err = rows.Err(); err != nil {
			return 0, err
		}
		return 0, nil
	}
	if err = rows.Scan(&count); err != nil {
		return 0, err
	}
	return count, rows.Err()
}
