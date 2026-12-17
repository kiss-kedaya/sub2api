//go:build unit

package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSanitizeSubsiteContactValue(t *testing.T) {
	t.Parallel()

	validCases := []struct {
		name string
		in   string
		want string
	}{
		{"empty clears field", "   ", ""},
		{"https link", " https://t.me/your_support ", "https://t.me/your_support"},
		{"wechat plain text", "微信号：kedaya_support", "微信号：kedaya_support"},
		{"qq with colon", "QQ: 123456789", "QQ: 123456789"},
		{"email plain text", "support@partner.example.com", "support@partner.example.com"},
		{"telegram handle", "@partner_support", "@partner_support"},
		{"long valid https link up to 512 bytes", "https://t.me/support?" + strings.Repeat("a", 340), "https://t.me/support?" + strings.Repeat("a", 340)},
		{"mixed contact note", "QQ群 987654321 / 微信 abc_123（工作时间 9:00-22:00）", "QQ群 987654321 / 微信 abc_123（工作时间 9:00-22:00）"},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SanitizeSubsiteContactValue(tc.in)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	invalidCases := []string{
		"javascript:alert(1)",
		"  Java Script : alert(1)",
		"vbscript:msgbox(1)",
		"http://support.example.test",
		"HTTP://support.example.test/help",
		"//support.example.test/help",
		"ftp://files.example.test",
		"data:text/html,<script>alert(1)</script>",
		"https://support.example.test/\r\nSet-Cookie: pwn=1",
		"https://support.example.test/\x00evil",
		"https://user:pass@support.example.test/help",
		"https://127.0.0.1/help",
		"微信: <b>abc</b>",
		"contact <script>alert(1)</script>",
		"line1\nline2",
		"path\\slash",
		"prefix javascript:alert(1)",
		"javascript&#58;alert(1)",
		"http&#58;//evil.example.test",
		"https&#58;//user:pass@evil.example.test/help",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		strings.Repeat("a", 301),
	}
	for _, raw := range invalidCases {
		t.Run("reject_"+raw, func(t *testing.T) {
			_, err := SanitizeSubsiteContactValue(raw)
			require.ErrorIs(t, err, ErrSubsiteBrandURLInvalid)
		})
	}
}

type emailResolveSubsiteRepo struct {
	*p0ConsoleFenceRepoStub
	usersByID    map[int64]*SubsiteUserSummary
	usersByEmail map[string]*SubsiteUserSummary
}

func (r *emailResolveSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	u := r.usersByID[userID]
	if u == nil || u.SubsiteID != subsiteID {
		return nil, ErrSubsiteUserNotMember
	}
	cp := *u
	return &cp, nil
}

func (r *emailResolveSubsiteRepo) GetSubsiteUserByEmail(_ context.Context, subsiteID int64, email string) (*SubsiteUserSummary, error) {
	u := r.usersByEmail[strings.ToLower(strings.TrimSpace(email))]
	if u == nil || u.SubsiteID != subsiteID {
		return nil, ErrSubsiteUserNotMember
	}
	cp := *u
	return &cp, nil
}

func TestSubsiteConsoleService_ResolveOwnerTransferTargetUser(t *testing.T) {
	t.Parallel()

	sub := &Subsite{ID: 7, OwnerUserID: 700, Status: SubsiteStatusActive}
	member := &SubsiteUserSummary{ID: 101, SubsiteID: 7, Email: "alice@sub.test"}
	trailingDotMember := &SubsiteUserSummary{ID: 103, SubsiteID: 7, Email: "dot@example.test."}
	foreign := &SubsiteUserSummary{ID: 202, SubsiteID: 9, Email: "bob@other.test"}
	repo := &emailResolveSubsiteRepo{
		p0ConsoleFenceRepoStub: &p0ConsoleFenceRepoStub{},
		usersByID: map[int64]*SubsiteUserSummary{
			101: member,
			103: trailingDotMember,
			202: foreign,
		},
		usersByEmail: map[string]*SubsiteUserSummary{
			"alice@sub.test":    member,
			"dot@example.test.": trailingDotMember,
			"bob@other.test":    foreign,
		},
	}
	svc := NewSubsiteConsoleService(
		NewSubsiteService(repo, nil, nil, nil, nil, nil),
		nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	ctx := context.Background()

	// By user_id only (backward compatible, no extra email lookup)
	uid, email, err := svc.ResolveOwnerTransferTargetUser(ctx, sub, 101, "")
	require.NoError(t, err)
	require.Equal(t, int64(101), uid)
	require.Equal(t, "", email)

	// By email only (case-insensitive)
	uid, email, err = svc.ResolveOwnerTransferTargetUser(ctx, sub, 0, "  Alice@Sub.Test ")
	require.NoError(t, err)
	require.Equal(t, int64(101), uid)
	require.Equal(t, "alice@sub.test", email)

	// Trailing-dot FQDN email accepted by CreateOwnerUser is also accepted here
	uid, email, err = svc.ResolveOwnerTransferTargetUser(ctx, sub, 0, "dot@example.test.")
	require.NoError(t, err)
	require.Equal(t, int64(103), uid)
	require.Equal(t, "dot@example.test.", email)

	// Both user_id and matching email
	uid, email, err = svc.ResolveOwnerTransferTargetUser(ctx, sub, 101, "ALICE@SUB.TEST")
	require.NoError(t, err)
	require.Equal(t, int64(101), uid)
	require.Equal(t, "alice@sub.test", email)

	// Both user_id and mismatched email rejected
	_, _, err = svc.ResolveOwnerTransferTargetUser(ctx, sub, 101, "other@sub.test")
	require.Error(t, err)

	// Cross-subsite email returns neutral ErrSubsiteUserNotMember
	_, _, err = svc.ResolveOwnerTransferTargetUser(ctx, sub, 0, "bob@other.test")
	require.ErrorIs(t, err, ErrSubsiteUserNotMember)

	// Missing both user_id and email
	_, _, err = svc.ResolveOwnerTransferTargetUser(ctx, sub, 0, "   ")
	require.Error(t, err)

	// Invalid email syntax
	_, _, err = svc.ResolveOwnerTransferTargetUser(ctx, sub, 0, "not-an-email")
	require.Error(t, err)
}
