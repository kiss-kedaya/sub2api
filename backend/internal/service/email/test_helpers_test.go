//go:build unit

package email

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestMain enables loopback/private SMTP and Cloudflare test server targets
// across package email unit tests.
func TestMain(m *testing.M) {
	SetSMTPAllowPrivateTargetsForTest(true)
	code := m.Run()
	SetSMTPAllowPrivateTargetsForTest(false)
	os.Exit(code)
}

func mustType[T any](t *testing.T, v any) T {
	t.Helper()
	out, ok := v.(T)
	if !ok {
		t.Fatalf("unexpected type %T", v)
	}
	return out
}

func itoaForTest(n int) string {
	return strconv.Itoa(n)
}

type subsiteEmailTestCache struct{}

func (c *subsiteEmailTestCache) GetVerificationCode(context.Context, string) (*VerificationCodeData, error) {
	return nil, nil
}

func (c *subsiteEmailTestCache) SetVerificationCode(context.Context, string, *VerificationCodeData, time.Duration) error {
	return nil
}

func (c *subsiteEmailTestCache) DeleteVerificationCode(context.Context, string) error {
	return nil
}

func (c *subsiteEmailTestCache) GetNotifyVerifyCode(context.Context, string) (*VerificationCodeData, error) {
	return nil, nil
}

func (c *subsiteEmailTestCache) SetNotifyVerifyCode(context.Context, string, *VerificationCodeData, time.Duration) error {
	return nil
}

func (c *subsiteEmailTestCache) DeleteNotifyVerifyCode(context.Context, string) error {
	return nil
}

func (c *subsiteEmailTestCache) GetPasswordResetToken(context.Context, string) (*PasswordResetTokenData, error) {
	return nil, nil
}

func (c *subsiteEmailTestCache) SetPasswordResetToken(context.Context, string, *PasswordResetTokenData, time.Duration) error {
	return nil
}

func (c *subsiteEmailTestCache) DeletePasswordResetToken(context.Context, string) error {
	return nil
}

func (c *subsiteEmailTestCache) IsPasswordResetEmailInCooldown(context.Context, string) bool {
	return false
}

func (c *subsiteEmailTestCache) SetPasswordResetEmailCooldown(context.Context, string, time.Duration) error {
	return nil
}

func (c *subsiteEmailTestCache) IncrNotifyCodeUserRate(context.Context, int64, time.Duration) (int64, error) {
	return 0, nil
}

func (c *subsiteEmailTestCache) GetNotifyCodeUserRate(context.Context, int64) (int64, error) {
	return 0, nil
}
