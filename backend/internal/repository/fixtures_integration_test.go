//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func mustCreateUser(t *testing.T, client *dbent.Client, u *service.User) *service.User {
	t.Helper()
	ctx := context.Background()

	if u.Email == "" {
		u.Email = "user-" + time.Now().Format(time.RFC3339Nano) + "@example.com"
	}
	if u.PasswordHash == "" {
		u.PasswordHash = "test-password-hash"
	}
	if u.Role == "" {
		u.Role = service.RoleUser
	}
	if u.Status == "" {
		u.Status = service.StatusActive
	}
	if u.Concurrency == 0 {
		u.Concurrency = 5
	}

	create := client.User.Create().
		SetEmail(u.Email).
		SetPasswordHash(u.PasswordHash).
		SetRole(u.Role).
		SetStatus(u.Status).
		SetBalance(u.Balance).
		SetConcurrency(u.Concurrency).
		SetUsername(u.Username).
		SetNotes(u.Notes)
	if !u.CreatedAt.IsZero() {
		create.SetCreatedAt(u.CreatedAt)
	}
	if !u.UpdatedAt.IsZero() {
		create.SetUpdatedAt(u.UpdatedAt)
	}

	created, err := create.Save(ctx)
	require.NoError(t, err, "create user")

	u.ID = created.ID
	u.CreatedAt = created.CreatedAt
	u.UpdatedAt = created.UpdatedAt

	if len(u.AllowedGroups) > 0 {
		q := clientFromContext(ctx, client)
		for _, groupID := range u.AllowedGroups {
			_, err := q.ExecContext(ctx, "INSERT INTO user_allowed_groups (user_id, group_id) VALUES ($1, $2)", u.ID, groupID)
			require.NoError(t, err, "create user_allowed_groups row")
		}
	}

	return u
}

func mustCreateGroup(t *testing.T, client *dbent.Client, g *service.Group) *service.Group {
	t.Helper()
	ctx := context.Background()

	if g.Platform == "" {
		g.Platform = service.PlatformAnthropic
	}
	if g.Status == "" {
		g.Status = service.StatusActive
	}
	if g.SubscriptionType == "" {
		g.SubscriptionType = service.SubscriptionTypeStandard
	}

	now := time.Now().UTC()
	createdAt := g.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := g.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	modelAllowlistJSON, err := marshalJSONString(service.DomainGroupModelAllowlist(g.ModelAllowlist), "groups.model_allowlist")
	require.NoError(t, err, "marshal model_allowlist")
	codexManifestJSON, err := marshalJSONString(g.CodexModelsManifestConfig, "groups.codex_models_manifest_config")
	require.NoError(t, err, "marshal codex_models_manifest_config")

	pairs := []sqlColVal{
		{"name", g.Name},
		{"platform", g.Platform},
		{"status", g.Status},
		{"subscription_type", g.SubscriptionType},
		{"rate_multiplier", g.RateMultiplier},
		{"is_exclusive", g.IsExclusive},
		{"force_openai_fast", g.ForceOpenAIFast},
		{"return_requested_model", g.ReturnRequestedModel},
		{"redact_upstream_errors", g.RedactUpstreamErrors},
		{"free_openai_fast", g.FreeOpenAIFast},
		{"model_allowlist", modelAllowlistJSON},
		{"codex_models_manifest_config", codexManifestJSON},
		{"profit_control_enabled", g.ProfitControlEnabled},
		{"profit_min_margin", g.ProfitMinMargin},
		{"profit_safety_buffer", g.ProfitSafetyBuffer},
		{"created_at", createdAt},
		{"updated_at", updatedAt},
	}
	if g.Description != "" {
		pairs = append(pairs, sqlColVal{"description", g.Description})
	}
	if g.DailyLimitUSD != nil {
		pairs = append(pairs, sqlColVal{"daily_limit_usd", *g.DailyLimitUSD})
	}
	if g.WeeklyLimitUSD != nil {
		pairs = append(pairs, sqlColVal{"weekly_limit_usd", *g.WeeklyLimitUSD})
	}
	if g.MonthlyLimitUSD != nil {
		pairs = append(pairs, sqlColVal{"monthly_limit_usd", *g.MonthlyLimitUSD})
	}
	if g.GrokModerationRefusalPrice != nil {
		pairs = append(pairs, sqlColVal{"grok_moderation_refusal_price", *g.GrokModerationRefusalPrice})
	}

	query, args := buildInsertSQL("groups", pairs, "id, created_at, updated_at")
	err = scanSingleRow(
		ctx,
		clientFromContext(ctx, client),
		query,
		args,
		&g.ID, &g.CreatedAt, &g.UpdatedAt,
	)
	require.NoError(t, err, "create group")
	return g
}

func mustCreateProxy(t *testing.T, client *dbent.Client, p *service.Proxy) *service.Proxy {
	t.Helper()
	ctx := context.Background()

	if p.Protocol == "" {
		p.Protocol = "http"
	}
	if p.Host == "" {
		p.Host = "127.0.0.1"
	}
	if p.Port == 0 {
		p.Port = 8080
	}
	if p.Status == "" {
		p.Status = service.StatusActive
	}

	now := time.Now().UTC()
	createdAt := p.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := p.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	var username, password any
	if p.Username != "" {
		username = p.Username
	}
	if p.Password != "" {
		password = p.Password
	}

	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, client),
		`INSERT INTO proxies (name, protocol, host, port, username, password, status, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 RETURNING id, created_at, updated_at`,
		[]any{p.Name, p.Protocol, p.Host, p.Port, username, password, p.Status, createdAt, updatedAt},
		&p.ID, &p.CreatedAt, &p.UpdatedAt,
	)
	require.NoError(t, err, "create proxy")
	return p
}

func mustCreateAccount(t *testing.T, client *dbent.Client, a *service.Account) *service.Account {
	t.Helper()
	ctx := context.Background()

	if a.Platform == "" {
		a.Platform = service.PlatformAnthropic
	}
	if a.Type == "" {
		a.Type = service.AccountTypeOAuth
	}
	if a.Status == "" {
		a.Status = service.StatusActive
	}
	if a.Concurrency == 0 {
		a.Concurrency = 3
	}
	if a.Priority == 0 {
		a.Priority = 50
	}
	if !a.Schedulable {
		a.Schedulable = true
	}
	if a.Credentials == nil {
		a.Credentials = map[string]any{}
	}
	if a.Extra == nil {
		a.Extra = map[string]any{}
	}

	now := time.Now().UTC()
	createdAt := a.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := a.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	credentialsJSON, err := marshalJSONString(a.Credentials, "accounts.credentials")
	require.NoError(t, err, "marshal credentials")
	extraJSON, err := marshalJSONString(a.Extra, "accounts.extra")
	require.NoError(t, err, "marshal extra")

	pairs := []sqlColVal{
		{"name", a.Name},
		{"platform", a.Platform},
		{"type", a.Type},
		{"credentials", credentialsJSON},
		{"extra", extraJSON},
		{"concurrency", a.Concurrency},
		{"priority", a.Priority},
		{"status", a.Status},
		{"schedulable", a.Schedulable},
		{"error_message", a.ErrorMessage},
		{"created_at", createdAt},
		{"updated_at", updatedAt},
	}
	if a.ProxyID != nil {
		pairs = append(pairs, sqlColVal{"proxy_id", *a.ProxyID})
	}
	if a.LastUsedAt != nil {
		pairs = append(pairs, sqlColVal{"last_used_at", *a.LastUsedAt})
	}
	if a.RateLimitedAt != nil {
		pairs = append(pairs, sqlColVal{"rate_limited_at", *a.RateLimitedAt})
	}
	if a.RateLimitResetAt != nil {
		pairs = append(pairs, sqlColVal{"rate_limit_reset_at", *a.RateLimitResetAt})
	}
	if a.OverloadUntil != nil {
		pairs = append(pairs, sqlColVal{"overload_until", *a.OverloadUntil})
	}
	if a.SessionWindowStart != nil {
		pairs = append(pairs, sqlColVal{"session_window_start", *a.SessionWindowStart})
	}
	if a.SessionWindowEnd != nil {
		pairs = append(pairs, sqlColVal{"session_window_end", *a.SessionWindowEnd})
	}
	if a.SessionWindowStatus != "" {
		pairs = append(pairs, sqlColVal{"session_window_status", a.SessionWindowStatus})
	}
	if a.ParentAccountID != nil {
		pairs = append(pairs, sqlColVal{"parent_account_id", *a.ParentAccountID})
	}
	if a.QuotaDimension != "" {
		pairs = append(pairs, sqlColVal{"quota_dimension", a.QuotaDimension})
	}

	query, args := buildInsertSQL("accounts", pairs, "id, created_at, updated_at")
	err = scanSingleRow(
		ctx,
		clientFromContext(ctx, client),
		query,
		args,
		&a.ID, &a.CreatedAt, &a.UpdatedAt,
	)
	require.NoError(t, err, "create account")
	return a
}

func mustCreateApiKey(t *testing.T, client *dbent.Client, k *service.APIKey) *service.APIKey {
	t.Helper()
	ctx := context.Background()

	if k.Status == "" {
		k.Status = service.StatusActive
	}
	if k.Key == "" {
		k.Key = "sk-" + time.Now().Format("150405.000000")
	}
	if k.Name == "" {
		k.Name = "default"
	}

	now := time.Now().UTC()
	createdAt := k.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := k.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	}
	pairs := []sqlColVal{
		{"user_id", k.UserID},
		{"key", k.Key},
		{"name", k.Name},
		{"status", k.Status},
		{"created_at", createdAt},
		{"updated_at", updatedAt},
	}
	if k.Quota != 0 {
		pairs = append(pairs, sqlColVal{"quota", k.Quota})
	}
	if k.QuotaUsed != 0 {
		pairs = append(pairs, sqlColVal{"quota_used", k.QuotaUsed})
	}
	if k.RateLimit5h != 0 {
		pairs = append(pairs, sqlColVal{"rate_limit_5h", k.RateLimit5h})
	}
	if k.RateLimit1d != 0 {
		pairs = append(pairs, sqlColVal{"rate_limit_1d", k.RateLimit1d})
	}
	if k.RateLimit7d != 0 {
		pairs = append(pairs, sqlColVal{"rate_limit_7d", k.RateLimit7d})
	}
	if k.Usage5h != 0 {
		pairs = append(pairs, sqlColVal{"usage_5h", k.Usage5h})
	}
	if k.Usage1d != 0 {
		pairs = append(pairs, sqlColVal{"usage_1d", k.Usage1d})
	}
	if k.Usage7d != 0 {
		pairs = append(pairs, sqlColVal{"usage_7d", k.Usage7d})
	}
	if k.Window5hStart != nil {
		pairs = append(pairs, sqlColVal{"window_5h_start", *k.Window5hStart})
	}
	if k.Window1dStart != nil {
		pairs = append(pairs, sqlColVal{"window_1d_start", *k.Window1dStart})
	}
	if k.Window7dStart != nil {
		pairs = append(pairs, sqlColVal{"window_7d_start", *k.Window7dStart})
	}
	if k.ExpiresAt != nil {
		pairs = append(pairs, sqlColVal{"expires_at", *k.ExpiresAt})
	}
	if k.GroupID != nil {
		pairs = append(pairs, sqlColVal{"group_id", *k.GroupID})
	}

	query, args := buildInsertSQL("api_keys", pairs, "id, created_at, updated_at")
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, client),
		query,
		args,
		&k.ID, &k.CreatedAt, &k.UpdatedAt,
	)
	require.NoError(t, err, "create api key")
	return k
}

func mustCreateRedeemCode(t *testing.T, client *dbent.Client, c *service.RedeemCode) *service.RedeemCode {
	t.Helper()
	ctx := context.Background()

	if c.Status == "" {
		c.Status = service.StatusUnused
	}
	if c.Type == "" {
		c.Type = service.RedeemTypeBalance
	}
	if c.Code == "" {
		c.Code = "rc-" + time.Now().Format("150405.000000")
	}

	createdAt := c.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	var usedBy, usedAt, groupID any
	if c.UsedBy != nil {
		usedBy = *c.UsedBy
	}
	if c.UsedAt != nil {
		usedAt = *c.UsedAt
	}
	if c.GroupID != nil {
		groupID = *c.GroupID
	}

	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, client),
		`INSERT INTO redeem_codes (code, type, value, status, used_by, used_at, notes, group_id, validity_days, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 RETURNING id, created_at`,
		[]any{c.Code, c.Type, c.Value, c.Status, usedBy, usedAt, c.Notes, groupID, c.ValidityDays, createdAt},
		&c.ID, &c.CreatedAt,
	)
	require.NoError(t, err, "create redeem code")
	return c
}

func mustCreateSubscription(t *testing.T, client *dbent.Client, s *service.UserSubscription) *service.UserSubscription {
	t.Helper()
	ctx := context.Background()

	if s.Status == "" {
		s.Status = service.SubscriptionStatusActive
	}
	now := time.Now()
	if s.StartsAt.IsZero() {
		s.StartsAt = now.Add(-1 * time.Hour)
	}
	if s.ExpiresAt.IsZero() {
		s.ExpiresAt = now.Add(24 * time.Hour)
	}
	if s.AssignedAt.IsZero() {
		s.AssignedAt = now
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = now
	}
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = now
	}

	var assignedBy any
	if s.AssignedBy != nil {
		assignedBy = *s.AssignedBy
	}

	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, client),
		`INSERT INTO user_subscriptions (
			user_id, group_id, starts_at, expires_at, status,
			daily_usage_usd, weekly_usage_usd, monthly_usage_usd,
			assigned_by, assigned_at, notes, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id, created_at, updated_at`,
		[]any{
			s.UserID, s.GroupID, s.StartsAt, s.ExpiresAt, s.Status,
			s.DailyUsageUSD, s.WeeklyUsageUSD, s.MonthlyUsageUSD,
			assignedBy, s.AssignedAt, s.Notes, s.CreatedAt, s.UpdatedAt,
		},
		&s.ID, &s.CreatedAt, &s.UpdatedAt,
	)
	require.NoError(t, err, "create user subscription")
	return s
}

func mustBindAccountToGroup(t *testing.T, client *dbent.Client, accountID, groupID int64, priority int) {
	t.Helper()
	ctx := context.Background()

	err := insertAccountGroups(ctx, clientFromContext(ctx, client), []service.AccountGroup{{
		AccountID: accountID,
		GroupID:   groupID,
		Priority:  priority,
	}})
	require.NoError(t, err, "create account_group")
}
