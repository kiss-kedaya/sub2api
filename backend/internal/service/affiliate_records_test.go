package service

import (
	"context"
	"math"
	"testing"
	"time"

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
}

func (r *stubAffiliateLedgerRepo) ListUserAffiliateRecords(_ context.Context, userID int64, filter UserAffiliateRecordFilter) ([]UserAffiliateRecord, int64, *UserAffiliateRecordSummary, error) {
	r.lastUserID = userID
	r.lastUserFilt = filter
	return nil, 0, nil, nil
}

func (r *stubAffiliateLedgerRepo) ListSubsiteAffiliateRecords(_ context.Context, subsiteID int64, filter SubsiteAffiliateRecordFilter) ([]SubsiteAffiliateRecord, int64, *SubsiteAffiliateRecordSummary, error) {
	r.lastSubID = subsiteID
	r.lastSubFilt = filter
	return nil, 0, nil, nil
}

func (r *stubAffiliateLedgerRepo) ListAffiliateRebateRecords(_ context.Context, filter AffiliateRecordFilter) ([]AffiliateRebateRecord, int64, error) {
	r.lastAdminFilt = filter
	return []AffiliateRebateRecord{}, 0, nil
}

func TestAffiliateRecordFilterValidation(t *testing.T) {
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

func TestParseAffiliateRecordTimeRange(t *testing.T) {
	start := ParseAffiliateRecordStartTime("2026-12-16", "Asia/Shanghai")
	end := ParseAffiliateRecordEndTime("2026-12-16", "Asia/Shanghai")
	require.NotNil(t, start)
	require.NotNil(t, end)
	require.Equal(t, 2026, start.Year())
	require.Equal(t, time.December, start.Month())
	require.Equal(t, 16, start.Day())
	require.Equal(t, 0, start.Hour())
	require.Equal(t, 23, end.Hour())
	require.Equal(t, 59, end.Minute())
	require.Equal(t, 59, end.Second())

	rfc := ParseAffiliateRecordStartTime("2026-12-16T08:30:00Z", "")
	require.NotNil(t, rfc)
	require.Equal(t, 8, rfc.UTC().Hour())
	require.Nil(t, ParseAffiliateRecordStartTime("not-a-date", ""))
	require.Nil(t, ParseAffiliateRecordEndTime("", ""))
}
