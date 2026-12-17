package service

import (
	"context"
	"math"
	"testing"
	"time"
	_ "time/tzdata"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type stubAffiliateLedgerRepo struct {
	AffiliateRepository
	lastUserID    int64
	lastUserFilt  UserAffiliateRecordFilter
	lastSubID     int64
	lastSubFilt   SubsiteAffiliateRecordFilter
	lastAdminFilt AffiliateRecordFilter
	userItems     []UserAffiliateRecord
	subsiteItems  []SubsiteAffiliateRecord
}

func (r *stubAffiliateLedgerRepo) ListUserAffiliateRecords(_ context.Context, userID int64, filter UserAffiliateRecordFilter) ([]UserAffiliateRecord, int64, *UserAffiliateRecordSummary, error) {
	r.lastUserID = userID
	r.lastUserFilt = filter
	if r.userItems != nil {
		out := append([]UserAffiliateRecord(nil), r.userItems...)
		return out, int64(len(out)), &UserAffiliateRecordSummary{}, nil
	}
	return nil, 0, nil, nil
}

func (r *stubAffiliateLedgerRepo) ListSubsiteAffiliateRecords(_ context.Context, subsiteID int64, filter SubsiteAffiliateRecordFilter) ([]SubsiteAffiliateRecord, int64, *SubsiteAffiliateRecordSummary, error) {
	r.lastSubID = subsiteID
	r.lastSubFilt = filter
	if r.subsiteItems != nil {
		out := append([]SubsiteAffiliateRecord(nil), r.subsiteItems...)
		return out, int64(len(out)), &SubsiteAffiliateRecordSummary{}, nil
	}
	return nil, 0, nil, nil
}

func (r *stubAffiliateLedgerRepo) ListAffiliateRebateRecords(_ context.Context, filter AffiliateRecordFilter) ([]AffiliateRebateRecord, int64, error) {
	r.lastAdminFilt = filter
	return []AffiliateRebateRecord{}, 0, nil
}

func TestAffiliateRecordFilterValidationAndEmailMasking(t *testing.T) {
	repo := &stubAffiliateLedgerRepo{}
	svc := NewAffiliateService(repo, nil, nil, nil)
	ctx := context.Background()

	// Valid "all" normalizes to empty string; pageSize capped at 100; page overflow resets to 1.
	items, total, summary, err := svc.ListUserAffiliateRecords(ctx, 11, UserAffiliateRecordFilter{
		Action:     "ALL",
		SourceType: " all ",
		Status:     "All",
		Page:       math.MaxInt,
		PageSize:   500,
	})
	require.NoError(t, err)
	require.Empty(t, items)
	require.NotNil(t, items)
	require.Zero(t, total)
	require.NotNil(t, summary)
	require.Equal(t, int64(11), repo.lastUserID)
	require.Equal(t, "", repo.lastUserFilt.Action)
	require.Equal(t, "", repo.lastUserFilt.SourceType)
	require.Equal(t, "", repo.lastUserFilt.Status)
	require.Equal(t, 1, repo.lastUserFilt.Page)
	require.Equal(t, 100, repo.lastUserFilt.PageSize)

	// User records MUST mask invitee_email identically to GET /api/v1/user/aff,
	// even when queried by an exact full email address.
	repo.userItems = []UserAffiliateRecord{
		{ID: 1, Action: AffiliateLedgerActionAccrue, InviteeEmail: "alice@example.com", InviteeUsername: "alice"},
		{ID: 2, Action: AffiliateLedgerActionTransfer, InviteeEmail: "", InviteeUsername: ""},
	}
	maskedItems, _, _, err := svc.ListUserAffiliateRecords(ctx, 11, UserAffiliateRecordFilter{
		Search: "  Alice@Example.COM  ",
	})
	require.NoError(t, err)
	require.Equal(t, "Alice@Example.COM", repo.lastUserFilt.Search)
	require.Len(t, maskedItems, 2)
	require.Equal(t, "a***@e***.com", maskedItems[0].InviteeEmail)
	require.Equal(t, "", maskedItems[1].InviteeEmail)
	repo.userItems = nil

	// Subsite-admin records keep full inviter & invitee emails unmasked.
	repo.subsiteItems = []SubsiteAffiliateRecord{
		{ID: 1, InviterEmail: "inviter@sub.test", InviteeEmail: "invitee@sub.test"},
	}
	subItems, _, _, err := svc.ListSubsiteAffiliateRecords(ctx, 77, SubsiteAffiliateRecordFilter{})
	require.NoError(t, err)
	require.Len(t, subItems, 1)
	require.Equal(t, "inviter@sub.test", subItems[0].InviterEmail)
	require.Equal(t, "invitee@sub.test", subItems[0].InviteeEmail)
	repo.subsiteItems = nil

	// Invalid action/source_type/status/source_user_id return 400 with exact reason codes.
	_, _, _, err = svc.ListUserAffiliateRecords(ctx, 11, UserAffiliateRecordFilter{Action: "bogus"})
	require.Equal(t, "INVALID_ACTION", infraerrors.Reason(err))

	_, _, _, err = svc.ListUserAffiliateRecords(ctx, 11, UserAffiliateRecordFilter{SourceType: "bogus"})
	require.Equal(t, "INVALID_SOURCE_TYPE", infraerrors.Reason(err))

	_, _, _, err = svc.ListUserAffiliateRecords(ctx, 11, UserAffiliateRecordFilter{Status: "bogus"})
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))

	zero := int64(0)
	_, _, _, err = svc.ListUserAffiliateRecords(ctx, 11, UserAffiliateRecordFilter{SourceUserID: &zero})
	require.Equal(t, "INVALID_SOURCE_USER_ID", infraerrors.Reason(err))

	// Subsite and Admin endpoints forbid transfer/transferred filters.
	_, _, _, err = svc.ListSubsiteAffiliateRecords(ctx, 77, SubsiteAffiliateRecordFilter{Action: "transfer"})
	require.Equal(t, "INVALID_ACTION", infraerrors.Reason(err))
	_, _, _, err = svc.ListSubsiteAffiliateRecords(ctx, 77, SubsiteAffiliateRecordFilter{SourceType: "transfer"})
	require.Equal(t, "INVALID_SOURCE_TYPE", infraerrors.Reason(err))
	_, _, _, err = svc.ListSubsiteAffiliateRecords(ctx, 77, SubsiteAffiliateRecordFilter{Status: "transferred"})
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))

	_, _, err = svc.AdminListRebateRecords(ctx, AffiliateRecordFilter{Action: "transfer"})
	require.Equal(t, "INVALID_ACTION", infraerrors.Reason(err))
	_, _, err = svc.AdminListRebateRecords(ctx, AffiliateRecordFilter{Status: "transferred"})
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))

	_, _, err = svc.AdminListRebateRecords(ctx, AffiliateRecordFilter{
		Action:     "refund_reversal",
		SourceType: "payment_order",
		Status:     "reversed",
		Page:       2,
		PageSize:   25,
	})
	require.NoError(t, err)
	require.Equal(t, "refund_reversal", repo.lastAdminFilt.Action)
	require.Equal(t, "payment_order", repo.lastAdminFilt.SourceType)
	require.Equal(t, "reversed", repo.lastAdminFilt.Status)
}

func TestParseAffiliateRecordTimeRange_StrictAndDSTSafe(t *testing.T) {
	// Standard timezone date-only bounds use exclusive next-day 00:00.
	start, err := ParseAffiliateRecordStartTime("2026-12-16", "Asia/Shanghai")
	require.NoError(t, err)
	end, exclusive, err := ParseAffiliateRecordEndTime("2026-12-16", "Asia/Shanghai")
	require.NoError(t, err)
	require.NotNil(t, start)
	require.NotNil(t, end)
	require.True(t, exclusive)
	require.Equal(t, 2026, start.Year())
	require.Equal(t, time.December, start.Month())
	require.Equal(t, 16, start.Day())
	require.Equal(t, 0, start.Hour())
	require.Equal(t, 17, end.Day())
	require.Equal(t, 0, end.Hour())
	require.Equal(t, 24*time.Hour, end.Sub(*start))

	// DST spring-forward skipped midnight: America/Sao_Paulo 2018-11-04 jumped 00:00 -> 01:00 (-02).
	// Next day 2018-11-05 must start cleanly at 00:00:00 -02 (23h civil day), NOT shifted to 01:00!
	spLoc, err := time.LoadLocation("America/Sao_Paulo")
	require.NoError(t, err)
	spStart, err := ParseAffiliateRecordStartTime("2018-11-04", "America/Sao_Paulo")
	require.NoError(t, err)
	spEnd, spExcl, err := ParseAffiliateRecordEndTime("2018-11-04", "America/Sao_Paulo")
	require.NoError(t, err)
	require.True(t, spExcl)
	require.Equal(t, 4, spStart.In(spLoc).Day())
	require.Equal(t, 3, spStart.Add(-time.Second).In(spLoc).Day())
	require.Equal(t, 5, spEnd.In(spLoc).Day())
	require.Equal(t, 0, spEnd.In(spLoc).Hour())
	require.Equal(t, 23*time.Hour, spEnd.Sub(*spStart))

	// Previous day's exclusive end must equal 2018-11-04's start with zero gap/overlap.
	spPrevEnd, spPrevExcl, err := ParseAffiliateRecordEndTime("2018-11-03", "America/Sao_Paulo")
	require.NoError(t, err)
	require.True(t, spPrevExcl)
	require.True(t, spPrevEnd.Equal(*spStart))

	// Explicit RFC3339 end_at preserves inclusive bound (exclusive=false).
	rfcStart, err := ParseAffiliateRecordStartTime("2026-12-16T08:30:00Z", "")
	require.NoError(t, err)
	require.NotNil(t, rfcStart)
	require.Equal(t, 8, rfcStart.UTC().Hour())

	rfcEnd, rfcExcl, err := ParseAffiliateRecordEndTime("2026-12-16T18:45:00Z", "")
	require.NoError(t, err)
	require.NotNil(t, rfcEnd)
	require.False(t, rfcExcl)

	// Empty inputs return nil, nil.
	emptyStart, err := ParseAffiliateRecordStartTime("   ", "")
	require.NoError(t, err)
	require.Nil(t, emptyStart)
	emptyEnd, emptyExcl, err := ParseAffiliateRecordEndTime("", "")
	require.NoError(t, err)
	require.Nil(t, emptyEnd)
	require.False(t, emptyExcl)

	// Malformed non-empty date strings fail with 400 reason codes instead of silently dropping bounds.
	badStart, err := ParseAffiliateRecordStartTime("not-a-date", "")
	require.Nil(t, badStart)
	require.Equal(t, "INVALID_START_AT", infraerrors.Reason(err))

	badEnd, badExcl, err := ParseAffiliateRecordEndTime("2026-13-45", "Asia/Shanghai")
	require.Nil(t, badEnd)
	require.False(t, badExcl)
	require.Equal(t, "INVALID_END_AT", infraerrors.Reason(err))
}
