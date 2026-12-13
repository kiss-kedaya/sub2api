//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// --- Helpers for P0 security unit tests ---

func buildSyntheticPNGHeader(width, height uint32, trailing []byte) []byte {
	var buf bytes.Buffer
	_, _ = buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // RGB color type
	writePNGChunk := func(chunkType string, data []byte) {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
		_, _ = buf.Write(lenBuf[:])
		_, _ = buf.WriteString(chunkType)
		_, _ = buf.Write(data)
		crc := crc32.NewIEEE()
		_, _ = crc.Write([]byte(chunkType))
		_, _ = crc.Write(data)
		var crcBuf [4]byte
		binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
		_, _ = buf.Write(crcBuf[:])
	}
	writePNGChunk("IHDR", ihdr)
	if len(trailing) > 0 {
		_, _ = buf.Write(trailing)
	}
	return buf.Bytes()
}

type p0SecAuthCacheSpy struct {
	byKey    []string
	byHash   []string
	byAPIKey []int64
	byUserID []int64
}

func (s *p0SecAuthCacheSpy) InvalidateAuthCacheByKey(_ context.Context, key string) {
	s.byKey = append(s.byKey, key)
}

func (s *p0SecAuthCacheSpy) InvalidateAuthCacheByHash(_ context.Context, keyHash string) {
	s.byHash = append(s.byHash, keyHash)
}

func (s *p0SecAuthCacheSpy) InvalidateAuthCacheForAPIKey(_ context.Context, apiKey *APIKey) {
	if apiKey != nil {
		s.byAPIKey = append(s.byAPIKey, apiKey.ID)
	}
}

func (s *p0SecAuthCacheSpy) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	s.byUserID = append(s.byUserID, userID)
}

func (s *p0SecAuthCacheSpy) InvalidateAuthCacheByGroupID(_ context.Context, _ int64) {}

type p0SecSubsiteRepoStub struct {
	SubsiteRepository
	subsites         map[int64]*Subsite
	userSubsiteIDs   map[int64]*int64
	wallet           *SubsiteWallet
	credits          []SubsiteCommissionCreditInput
	hourlyDeltas     []SubsiteUsageDeltaInput
	dailyDeltas      []SubsiteUsageDeltaInput
	atomicTarget     string
	atomicRefunded   decimal.Decimal
	atomicErr        error
	atomicCalled     int
	fundingSourceOut string
	fundingSourceErr error
	legacyRevokeErr  error
	userSummary      *SubsiteUserSummary
}

func (r *p0SecSubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *p0SecSubsiteRepoStub) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *p0SecSubsiteRepoStub) UpdateSubsiteStatus(_ context.Context, id int64, status string, _ *int64, _ *string) (*Subsite, error) {
	s, ok := r.subsites[id]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	s.Status = status
	cp := *s
	return &cp, nil
}

func (r *p0SecSubsiteRepoStub) ListDomainsBySubsiteID(_ context.Context, _ int64) ([]SubsiteDomain, error) {
	return nil, nil
}

func (r *p0SecSubsiteRepoStub) GetWalletBySubsiteID(_ context.Context, _ int64) (*SubsiteWallet, error) {
	if r.wallet != nil {
		cp := *r.wallet
		return &cp, nil
	}
	return &SubsiteWallet{}, nil
}

func (r *p0SecSubsiteRepoStub) EnsureWallet(ctx context.Context, subsiteID int64) (*SubsiteWallet, error) {
	return r.GetWalletBySubsiteID(ctx, subsiteID)
}

func (r *p0SecSubsiteRepoStub) CountUsersBySubsiteIDs(_ context.Context, ids []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(ids))
	return out, nil
}

func (r *p0SecSubsiteRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *p0SecSubsiteRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *p0SecSubsiteRepoStub) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *p0SecSubsiteRepoStub) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if r.userSubsiteIDs != nil {
		if sid, ok := r.userSubsiteIDs[userID]; ok && sid != nil {
			v := *sid
			return &v, nil
		}
		return nil, nil
	}
	for id := range r.subsites {
		v := id
		return &v, nil
	}
	return nil, nil
}

func (r *p0SecSubsiteRepoStub) CreditFrozenCommissionAtomic(_ context.Context, in SubsiteCommissionCreditInput) (bool, error) {
	r.credits = append(r.credits, in)
	return true, nil
}

func (r *p0SecSubsiteRepoStub) UpsertUsageHourlyDelta(_ context.Context, in SubsiteUsageDeltaInput) error {
	r.hourlyDeltas = append(r.hourlyDeltas, in)
	return nil
}

func (r *p0SecSubsiteRepoStub) UpsertUsageDailyDelta(_ context.Context, in SubsiteUsageDeltaInput) error {
	r.dailyDeltas = append(r.dailyDeltas, in)
	return nil
}

func (r *p0SecSubsiteRepoStub) GetSubsiteUserByID(_ context.Context, _, _ int64) (*SubsiteUserSummary, error) {
	if r.userSummary != nil {
		return r.userSummary, nil
	}
	return &SubsiteUserSummary{ID: 100}, nil
}

func (r *p0SecSubsiteRepoStub) RevokeUnusedSubsiteRedeemCodeWithTargetAtomic(_ context.Context, _, _, _ int64, _ string) (decimal.Decimal, string, error) {
	r.atomicCalled++
	if r.atomicErr != nil {
		return decimal.Zero, "", r.atomicErr
	}
	return r.atomicRefunded, r.atomicTarget, nil
}

func (r *p0SecSubsiteRepoStub) GetSubsiteRedeemCodeFundingSource(_ context.Context, _, _ int64) (string, error) {
	return r.fundingSourceOut, r.fundingSourceErr
}

func (r *p0SecSubsiteRepoStub) RevokeUnusedSubsiteRedeemCodeAtomic(_ context.Context, _, _, _ int64, _, _ string) (decimal.Decimal, error) {
	return r.atomicRefunded, r.legacyRevokeErr
}

type p0SecAPIKeyRepoStub struct {
	APIKeyRepository
	key     *APIKey
	updated *APIKey
}

func (r *p0SecAPIKeyRepoStub) GetByID(_ context.Context, id int64) (*APIKey, error) {
	if r.key != nil && r.key.ID == id {
		cp := *r.key
		return &cp, nil
	}
	return nil, ErrAPIKeyNotFound
}

func (r *p0SecAPIKeyRepoStub) Update(_ context.Context, key *APIKey, _ APIKeyUpdateFields) error {
	cp := *key
	r.updated = &cp
	return nil
}

type p0SecUserRepoStub struct {
	UserRepository
	users map[int64]*User
}

func (r *p0SecUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

type p0SecUsageBillingRepoStub struct {
	UsageBillingRepository
	res *UsageBillingApplyResult
}

func (r *p0SecUsageBillingRepoStub) Apply(_ context.Context, _ *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	return r.res, nil
}

type p0SecMediaBillingRepoStub struct {
	MediaBillingJobRepository
	applyRes  *UsageBillingApplyResult
	completed []string
}

func (r *p0SecMediaBillingRepoStub) ApplyMediaBillingJob(_ context.Context, _ string) (*UsageBillingApplyResult, error) {
	return r.applyRes, nil
}

func (r *p0SecMediaBillingRepoStub) CompleteMediaBillingJob(_ context.Context, id string) error {
	r.completed = append(r.completed, id)
	return nil
}

type p0SecUsageLogRepoStub struct {
	UsageLogRepository
	logs []*UsageLog
}

func (r *p0SecUsageLogRepoStub) Create(_ context.Context, log *UsageLog) (bool, error) {
	if log != nil {
		cp := *log
		r.logs = append(r.logs, &cp)
	}
	return true, nil
}

// --- P0-1 Console Service Tests ---

func TestP0_1_SubsiteConsole_RevokeOwnerRedeemCode_AtomicTargetAndCacheSync(t *testing.T) {
	ctx := context.Background()
	sub := &Subsite{ID: 7, OwnerUserID: 50, Status: SubsiteStatusActive}

	t.Run("commission refund does not invalidate owner personal balance auth cache", func(t *testing.T) {
		repo := &p0SecSubsiteRepoStub{
			subsites:       map[int64]*Subsite{7: sub},
			atomicTarget:   "commission",
			atomicRefunded: decimal.NewFromInt(20),
		}
		spy := &p0SecAuthCacheSpy{}
		consoleSvc := NewSubsiteConsoleService(NewSubsiteService(repo, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, nil, spy, nil)

		refunded, target, err := consoleSvc.RevokeOwnerRedeemCode(ctx, sub, 901)
		require.NoError(t, err)
		require.InDelta(t, 20.0, refunded, 1e-9)
		require.Equal(t, "commission", target)
		require.Equal(t, 1, repo.atomicCalled)
		require.Empty(t, spy.byUserID, "commission refund must not touch owner balance auth cache")
	})

	t.Run("balance refund invalidates owner auth cache", func(t *testing.T) {
		repo := &p0SecSubsiteRepoStub{
			subsites:       map[int64]*Subsite{7: sub},
			atomicTarget:   "balance",
			atomicRefunded: decimal.NewFromInt(20),
		}
		spy := &p0SecAuthCacheSpy{}
		consoleSvc := NewSubsiteConsoleService(NewSubsiteService(repo, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, nil, spy, nil)

		refunded, target, err := consoleSvc.RevokeOwnerRedeemCode(ctx, sub, 902)
		require.NoError(t, err)
		require.InDelta(t, 20.0, refunded, 1e-9)
		require.Equal(t, "balance", target)
		require.Equal(t, []int64{50}, spy.byUserID)
	})
}

func TestP0_1_SubsiteConsole_AdminResumeInvalidatesAuthCacheAndDisableKeyUsesHash(t *testing.T) {
	ctx := context.Background()

	t.Run("AdminResumeSubsite invalidates owner auth cache after detach", func(t *testing.T) {
		sub := &Subsite{ID: 12, OwnerUserID: 88, Status: SubsiteStatusSuspended}
		repo := &p0SecSubsiteRepoStub{
			subsites: map[int64]*Subsite{12: sub},
		}
		spy := &p0SecAuthCacheSpy{}
		consoleSvc := NewSubsiteConsoleService(NewSubsiteService(repo, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, nil, spy, nil)

		_, err := consoleSvc.AdminResumeSubsite(ctx, 12, 1, "re-enabled")
		require.NoError(t, err)
		require.Equal(t, []int64{88}, spy.byUserID)
	})

	t.Run("DisableOwnerUserAPIKey invalidates by hash, never double-hashing via InvalidateAuthCacheByKey", func(t *testing.T) {
		sub := &Subsite{ID: 12, OwnerUserID: 88, Status: SubsiteStatusActive}
		subID := int64(12)
		repo := &p0SecSubsiteRepoStub{
			subsites:    map[int64]*Subsite{12: sub},
			userSummary: &SubsiteUserSummary{ID: 201},
		}
		userRepo := &p0SecUserRepoStub{
			users: map[int64]*User{
				201: {ID: 201, Role: RoleUser, SubsiteID: &subID},
			},
		}
		keyHash := strings.Repeat("a", 64)
		apiKeyRepo := &p0SecAPIKeyRepoStub{
			key: &APIKey{ID: 501, UserID: 201, KeyHash: keyHash, Status: StatusAPIKeyActive},
		}
		spy := &p0SecAuthCacheSpy{}
		consoleSvc := NewSubsiteConsoleService(NewSubsiteService(repo, nil, nil, nil, nil, nil), userRepo, apiKeyRepo, nil, nil, nil, nil, nil, spy, nil)

		err := consoleSvc.DisableOwnerUserAPIKey(ctx, sub, 201, 501)
		require.NoError(t, err)
		require.Empty(t, spy.byKey, "must NEVER pass key.KeyHash into InvalidateAuthCacheByKey")
		require.Equal(t, []string{keyHash}, spy.byHash)
		require.Equal(t, []int64{201}, spy.byUserID)
	})
}

// --- P0-3 Avatar Decompression Bomb & Full Decode Tests ---

func TestP0_3_InlineAvatar_DecompressionBombAndCorruptPNGRejected(t *testing.T) {
	t.Run("rejects 25000x25000 PNG decompression bomb before full pixel allocation", func(t *testing.T) {
		bombPNG := buildSyntheticPNGHeader(25000, 25000, nil)
		require.Less(t, len(bombPNG), targetAvatarBytes)
		payload := "data:image/png;base64," + base64.StdEncoding.EncodeToString(bombPNG)

		repo := &mockUserRepo{}
		svc := NewUserService(repo, nil, nil, nil)
		_, err := svc.SetAvatar(context.Background(), 301, payload)
		require.ErrorIs(t, err, ErrAvatarTooLarge)
		require.Empty(t, repo.upsertAvatarArgs)
	})

	t.Run("rejects PNG exceeding dimension or total pixel bounds", func(t *testing.T) {
		cases := []struct {
			name string
			w, h uint32
		}{
			{name: "width_exceeds_4096", w: 4097, h: 1},
			{name: "height_exceeds_4096", w: 1, h: 4097},
			{name: "pixels_exceed_16m", w: 4001, h: 4001},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw := buildSyntheticPNGHeader(tc.w, tc.h, nil)
				payload := "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
				_, err := normalizeInlineUserAvatarInput(payload)
				require.ErrorIs(t, err, ErrAvatarTooLarge)
			})
		}
	})

	t.Run("rejects <=20KB corrupted PNG that passes DecodeConfig but fails image.Decode", func(t *testing.T) {
		// Valid 8x8 PNG header + garbage trailing bytes (no valid IDAT/IEND).
		corruptPNG := buildSyntheticPNGHeader(8, 8, []byte("not-valid-idat-payload"))
		require.Less(t, len(corruptPNG), targetAvatarBytes)
		// Confirm image.DecodeConfig alone WOULD succeed on this payload.
		cfg, format, cfgErr := image.DecodeConfig(bytes.NewReader(corruptPNG))
		require.NoError(t, cfgErr)
		require.Equal(t, "png", format)
		require.Equal(t, 8, cfg.Width)
		require.Equal(t, 8, cfg.Height)

		payload := "data:image/png;base64," + base64.StdEncoding.EncodeToString(corruptPNG)
		repo := &mockUserRepo{}
		svc := NewUserService(repo, nil, nil, nil)
		_, err := svc.SetAvatar(context.Background(), 302, payload)
		require.ErrorIs(t, err, ErrAvatarInvalid)
		require.Empty(t, repo.upsertAvatarArgs)
	})

	t.Run("rejects oversized base64 string before DecodeString allocation", func(t *testing.T) {
		tooLong := strings.Repeat("A", base64.StdEncoding.EncodedLen(maxInlineAvatarBytes)+4)
		payload := "data:image/png;base64," + tooLong
		_, err := normalizeInlineUserAvatarInput(payload)
		require.ErrorIs(t, err, ErrAvatarTooLarge)
	})

	t.Run("accepts valid small PNG avatar and strips arbitrary data-URL parameters", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 16))))
		cleanB64 := base64.StdEncoding.EncodeToString(buf.Bytes())
		payload := "data:image/png;charset=utf-8;foo=bar;base64," + cleanB64

		out, err := normalizeInlineUserAvatarInput(payload)
		require.NoError(t, err)
		require.Equal(t, "image/png", out.ContentType)
		require.Equal(t, buf.Len(), out.ByteSize)
		require.Equal(t, "data:image/png;base64,"+cleanB64, out.URL)
	})
}

// --- P0-5 Overdraft Commission Cap Tests ---

func TestP0_5_OverdraftCommissionCap(t *testing.T) {
	ctx := context.Background()
	subID := int64(21)
	gid := int64(31)

	newFixture := func() (*p0SecSubsiteRepoStub, *SubsiteService) {
		repo := &p0SecSubsiteRepoStub{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
		}
		return repo, NewSubsiteService(repo, nil, nil, nil, nil, nil)
	}

	t.Run("zero collected amount skips spread commission completely while preserving usage rollups", func(t *testing.T) {
		repo, subSvc := newFixture()
		collected := 0.0
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			User:                 &User{ID: 101, SubsiteID: &subID},
			UserID:               101,
			GroupID:              &gid,
			SourceType:           SubsiteLedgerSourceUsage,
			SourceRefID:          "req-overdraft-zero",
			BaseCostUSD:          1.0,
			BilledAmountUSD:      100.0,
			CollectedAmountUSD:   &collected,
			Tokens:               4321,
			HasFrozenRates:       true,
			AppliedEffectiveRate: 100.0,
			AppliedFloorRate:     1.0,
			SpreadEligible:       true,
		}))
		require.Empty(t, repo.credits, "zero collected balance must yield zero owner commission")
		require.Len(t, repo.hourlyDeltas, 1, "zero collection must preserve hourly request/token rollup")
		require.Len(t, repo.dailyDeltas, 1, "zero collection must preserve daily request/token rollup")
		require.Equal(t, int64(4321), repo.hourlyDeltas[0].Tokens)
		require.True(t, repo.hourlyDeltas[0].BilledAmount.IsZero())
		require.True(t, repo.hourlyDeltas[0].SpreadAmount.IsZero())

		// Sub-1e-8 positive collected value that truncates to 0 must also preserve rollups with zero commission.
		tiny := 1e-10
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			User:                 &User{ID: 101, SubsiteID: &subID},
			UserID:               101,
			GroupID:              &gid,
			SourceType:           SubsiteLedgerSourceUsage,
			SourceRefID:          "req-overdraft-tiny-trunc-zero",
			BaseCostUSD:          1.0,
			BilledAmountUSD:      100.0,
			CollectedAmountUSD:   &tiny,
			Tokens:               123,
			HasFrozenRates:       true,
			AppliedEffectiveRate: 100.0,
			AppliedFloorRate:     1.0,
			SpreadEligible:       true,
		}))
		require.Empty(t, repo.credits)
		require.Len(t, repo.hourlyDeltas, 2)
		require.Equal(t, int64(123), repo.hourlyDeltas[1].Tokens)
	})

	t.Run("high-markup overdraft where collected <= platform floor yields zero commission", func(t *testing.T) {
		repo, subSvc := newFixture()
		// Attacker deposits $1, sets 10000x markup on $1 real API call ($10000 billed, $1 floor).
		collected := 1.0
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			User:                 &User{ID: 101, SubsiteID: &subID},
			UserID:               101,
			GroupID:              &gid,
			SourceType:           SubsiteLedgerSourceUsage,
			SourceRefID:          "req-overdraft-markup-attack",
			BaseCostUSD:          1.0,
			BilledAmountUSD:      10000.0,
			CollectedAmountUSD:   &collected,
			HasFrozenRates:       true,
			AppliedEffectiveRate: 10000.0,
			AppliedFloorRate:     1.0,
			SpreadEligible:       true,
		}))
		require.Empty(t, repo.credits, "platform recovers floor cost first; zero surplus means zero commission")
	})

	t.Run("partial overdraft above floor caps spread to collected minus platform floor", func(t *testing.T) {
		repo, subSvc := newFixture()
		// Floor=$1, Billed=$10 (10x), Collected=$4 -> Platform=$1, Spread=$3 (not $9).
		collected := 4.0
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			User:                 &User{ID: 101, SubsiteID: &subID},
			UserID:               101,
			GroupID:              &gid,
			SourceType:           SubsiteLedgerSourceUsage,
			SourceRefID:          "req-overdraft-partial",
			BaseCostUSD:          1.0,
			BilledAmountUSD:      10.0,
			CollectedAmountUSD:   &collected,
			HasFrozenRates:       true,
			AppliedEffectiveRate: 10.0,
			AppliedFloorRate:     1.0,
			SpreadEligible:       true,
		}))
		require.Len(t, repo.credits, 1)
		require.True(t, repo.credits[0].BilledAmount.Equal(decimal.NewFromInt(4)))
		require.True(t, repo.credits[0].PlatformCost.Equal(decimal.NewFromInt(1)))
		require.True(t, repo.credits[0].SpreadAmount.Equal(decimal.NewFromInt(3)))
	})

	t.Run("self-operated balance_only partial overdraft scales 96% commission to collected amount", func(t *testing.T) {
		repo, subSvc := newFixture()
		collected := 5.0
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			User:                    &User{ID: 101, SubsiteID: &subID},
			UserID:                  101,
			Group:                   &Group{ID: gid, SubsiteID: &subID},
			GroupID:                 &gid,
			SourceType:              SubsiteLedgerSourceUsage,
			SourceRefID:             "req-selfop-overdraft-partial",
			BaseCostUSD:             10.0,
			BilledAmountUSD:         10.0,
			CollectedAmountUSD:      &collected,
			SelfOperated:            true,
			SelfOperatedFundingMode: SubsiteFundingModeBalanceOnly,
		}))
		require.Len(t, repo.credits, 1)
		require.True(t, repo.credits[0].BilledAmount.Equal(decimal.NewFromInt(5)))
		require.True(t, repo.credits[0].PlatformCost.Equal(decimal.RequireFromString("0.2")))
		require.True(t, repo.credits[0].SpreadAmount.Equal(decimal.RequireFromString("4.8")))
	})

	t.Run("gateway applyUsageBilling caps spread via UsageBillingApplyResult.CollectedAmount", func(t *testing.T) {
		repo, subSvc := newFixture()
		zeroCollected := 0.0
		billingRepo := &p0SecUsageBillingRepoStub{
			res: &UsageBillingApplyResult{
				Applied:            true,
				BalanceOverdrafted: true,
				CollectedAmount:    &zeroCollected,
			},
		}
		applied, err := applyUsageBilling(ctx, "req-gw-overdraft-0", &UsageLog{
			RequestID:  "req-gw-overdraft-0",
			UserID:     101,
			GroupID:    &gid,
			TotalCost:  1.0,
			ActualCost: 100.0,
			CreatedAt:  time.Now(),
		}, &postUsageBillingParams{
			Cost:                  &CostBreakdown{TotalCost: 1.0, ActualCost: 100.0},
			User:                  &User{ID: 101, SubsiteID: &subID},
			APIKey:                &APIKey{ID: 1, UserID: 101, GroupID: &gid},
			Account:               &Account{ID: 1},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  100.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: true,
		}, &billingDeps{
			deferredService: &DeferredService{},
			subsiteService:  subSvc,
		}, billingRepo)
		require.NoError(t, err)
		require.True(t, applied)
		require.Empty(t, repo.credits, "gateway applyUsageBilling must skip commission when CollectedAmount == 0")
	})

	t.Run("media billing and cached content charge respect CollectedAmount overdraft cap", func(t *testing.T) {
		repo, subSvc := newFixture()
		partialCollected := 3.0
		mediaRepo := &p0SecMediaBillingRepoStub{
			applyRes: &UsageBillingApplyResult{
				Applied:            true,
				BalanceOverdrafted: true,
				CollectedAmount:    &partialCollected,
			},
		}
		usageLogRepo := &p0SecUsageLogRepoStub{}
		openaiSvc := &OpenAIGatewayService{
			mediaBillingJobs: mediaRepo,
			usageLogRepo:     usageLogRepo,
			subsiteService:   subSvc,
		}
		job := &MediaBillingJob{
			ID:      "media_overdraft_1",
			Kind:    MediaBillingKindImage,
			UserID:  101,
			GroupID: gid,
			Intent: &MediaBillingIntent{
				Command: UsageBillingCommand{
					RequestID:   "req-media-overdraft-1",
					UserID:      101,
					APIKeyID:    1,
					AccountID:   1,
					BalanceCost: 10.0,
				},
				Usage: UsageLog{
					RequestID:  "req-media-overdraft-1",
					UserID:     101,
					APIKeyID:   1,
					AccountID:  1,
					GroupID:    &gid,
					TotalCost:  1.0,
					ActualCost: 10.0,
					CreatedAt:  time.Now(),
				},
				SubsiteHasFrozenRates: true,
				SubsiteEffectiveRate:  10.0,
				SubsiteFloorRate:      1.0,
				SubsiteSpreadEligible: true,
			},
		}
		require.NoError(t, openaiSvc.settleMediaBillingJob(ctx, job, nil))
		require.Len(t, repo.credits, 1)
		require.True(t, repo.credits[0].SpreadAmount.Equal(decimal.NewFromInt(2)), "media spread capped at collected(3) - floor(1) = 2")

		// Cached content charge with zero collected -> skips commission completely.
		zeroCollected := 0.0
		gwSvc := &GatewayService{
			usageBillingRepo: &p0SecUsageBillingRepoStub{
				res: &UsageBillingApplyResult{
					Applied:            true,
					BalanceOverdrafted: true,
					CollectedAmount:    &zeroCollected,
				},
			},
			usageLogRepo:   usageLogRepo,
			subsiteService: subSvc,
		}
		ccReqID := GeminiCachedContentUsageRequestIDPrefix + "overdraft-0"
		require.NoError(t, gwSvc.ApplyCachedContentCharge(ctx, &MediaBillingIntent{
			Command: UsageBillingCommand{
				RequestID:   ccReqID,
				UserID:      101,
				APIKeyID:    1,
				AccountID:   1,
				BalanceCost: 50.0,
			},
			Usage: UsageLog{
				RequestID:  ccReqID,
				UserID:     101,
				APIKeyID:   1,
				AccountID:  1,
				GroupID:    &gid,
				TotalCost:  1.0,
				ActualCost: 50.0,
				CreatedAt:  time.Now(),
			},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  50.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: true,
		}))
		require.Len(t, repo.credits, 1, "cached content with zero collected must not add a second commission credit")
		require.Len(t, repo.hourlyDeltas, 2, "cached content with zero collected must still record usage rollup")
	})

	t.Run("deferred merge-settlement result without CollectedAmount fails closed and buildUsageBillingCommand forces sync for subsite users", func(t *testing.T) {
		repo, subSvc := newFixture()
		// Even if a deferred result with nil CollectedAmount reaches gateway/media/cached-content callers,
		// it must fail closed (0 commission) rather than granting uncapped spread.
		deferredRes := &UsageBillingApplyResult{
			Applied:                   true,
			BalanceSettlementDeferred: true,
		}
		collectedPtr := resolveSubsiteSpreadCollectedAmount(deferredRes, 100.0, false)
		require.NotNil(t, collectedPtr)
		require.Equal(t, 0.0, *collectedPtr)

		billingRepo := &p0SecUsageBillingRepoStub{res: deferredRes}
		applied, err := applyUsageBilling(ctx, "req-deferred-fail-closed", &UsageLog{
			RequestID:  "req-deferred-fail-closed",
			UserID:     101,
			GroupID:    &gid,
			TotalCost:  1.0,
			ActualCost: 100.0,
			CreatedAt:  time.Now(),
		}, &postUsageBillingParams{
			Cost:                  &CostBreakdown{TotalCost: 1.0, ActualCost: 100.0},
			User:                  &User{ID: 101, SubsiteID: &subID},
			APIKey:                &APIKey{ID: 1, UserID: 101, GroupID: &gid},
			Account:               &Account{ID: 1},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  100.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: true,
		}, &billingDeps{
			deferredService: &DeferredService{},
			subsiteService:  subSvc,
		}, billingRepo)
		require.NoError(t, err)
		require.True(t, applied)
		require.Empty(t, repo.credits, "deferred debit without collection info must not credit uncapped commission")
		require.Len(t, repo.hourlyDeltas, 1)

		// buildUsageBillingCommand marks subsite balance charges SyncBalanceForSubsiteSpread=true
		// without changing RequestFingerprint, while leaving main-site users on merge settlement.
		subCmd := buildUsageBillingCommand("req-fp-1", nil, &postUsageBillingParams{
			Cost:                  &CostBreakdown{TotalCost: 1.0, ActualCost: 10.0},
			User:                  &User{ID: 101, SubsiteID: &subID},
			APIKey:                &APIKey{ID: 1, UserID: 101, GroupID: &gid},
			Account:               &Account{ID: 1},
			SubsiteSpreadEligible: true,
		})
		mainCmd := buildUsageBillingCommand("req-fp-1", nil, &postUsageBillingParams{
			Cost:    &CostBreakdown{TotalCost: 1.0, ActualCost: 10.0},
			User:    &User{ID: 101},
			APIKey:  &APIKey{ID: 1, UserID: 101, GroupID: &gid},
			Account: &Account{ID: 1},
		})
		require.True(t, subCmd.SyncBalanceForSubsiteSpread)
		require.False(t, mainCmd.SyncBalanceForSubsiteSpread)
		require.Equal(t, mainCmd.RequestFingerprint, subCmd.RequestFingerprint, "SyncBalanceForSubsiteSpread must not alter RequestFingerprint")
	})

	t.Run("preauthorized overdraft caps commission across gateway, media, and cached content without penalizing concurrent held requests", func(t *testing.T) {
		// Unit verification of exact preauth collection math:
		// 1) User had $4, held $0.01, finalized $10 -> walletAfter = -$6 -> collected = $4.
		c1, od1 := computePreauthFinalizedCollectedAmount(10.0, 0.01, -6.0)
		require.True(t, od1)
		require.InDelta(t, 4.0, c1, 1e-9)

		// 2) Concurrent hold preservation: Req B held $9.99 (fully pre-paid), Req A overdrafted wallet to -$99.99.
		// Req B finalizes $9.99 -> excess=0 -> full $9.99 collected, NOT overdrafted.
		c2, od2 := computePreauthFinalizedCollectedAmount(9.99, 9.99, -99.99)
		require.False(t, od2)
		require.InDelta(t, 9.99, c2, 1e-9)

		// 3) End-to-end gateway applyUsageBilling with PREAUTH=true overdraft:
		// User had $1.00, held $0.01, billed $100.00 (floor $0.01, 10000x markup) -> walletAfter = -$99.00.
		// Spread must be capped at $1.00 - $0.01 = $0.99 (NOT $99.99).
		repo, subSvc := newFixture()
		preauthWallet := &p0SecPreauthWalletStub{
			finalizeRes: LiveBalanceResult{
				Outcome:          LiveBalanceOutcomeApplied,
				State:            LiveBalanceAttemptFinalized,
				AvailableBalance: -99.00,
				ReservedAmount:   0.01,
				ActualAmount:     100.0,
			},
		}
		preauthRepo := &p0SecPreauthRepoStub{}
		preauthSvc := &BalancePreauthorizationService{
			wallet: preauthWallet,
			repo:   preauthRepo,
		}
		guard := &BalancePreauthorizationGuard{
			core: &balancePreauthorizationGuardCore{
				service:    preauthSvc,
				requestID:  "req-preauth-overdraft-1",
				apiKeyID:   1,
				userID:     101,
				attemptID:  "att-1",
				holdAmount: 0.01,
				ownerToken: 1,
			},
			ownerToken: 1,
		}
		preauthCtx := ContextWithBalancePreauthorizationGuard(ctx, guard)
		applied, err := applyUsageBilling(preauthCtx, "req-preauth-overdraft-1", &UsageLog{
			RequestID:  "req-preauth-overdraft-1",
			UserID:     101,
			GroupID:    &gid,
			TotalCost:  0.01,
			ActualCost: 100.0,
			CreatedAt:  time.Now(),
		}, &postUsageBillingParams{
			Cost:                  &CostBreakdown{TotalCost: 0.01, ActualCost: 100.0},
			User:                  &User{ID: 101, SubsiteID: &subID},
			APIKey:                &APIKey{ID: 1, UserID: 101, GroupID: &gid},
			Account:               &Account{ID: 1},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  10000.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: true,
		}, &billingDeps{
			deferredService: &DeferredService{},
			subsiteService:  subSvc,
		}, &p0SecUsageBillingRepoStub{
			res: &UsageBillingApplyResult{
				Applied:                    true,
				BalanceFinalizationPending: true,
			},
		})
		require.NoError(t, err)
		require.True(t, applied)
		require.Len(t, repo.credits, 1)
		require.True(t, repo.credits[0].BilledAmount.Equal(decimal.RequireFromString("1")), "billed capped to collected $1")
		require.True(t, repo.credits[0].PlatformCost.Equal(decimal.RequireFromString("0.01")), "platform floor $0.01 recovered first")
		require.True(t, repo.credits[0].SpreadAmount.Equal(decimal.RequireFromString("0.99")), "spread capped to $0.99 instead of $99.99")

		// 4) End-to-end media billing with PREAUTH=true overdraft (SettleConsumptionSpread runs AFTER guard.Finalize):
		mediaGuard := &BalancePreauthorizationGuard{
			core: &balancePreauthorizationGuardCore{
				service:    preauthSvc,
				requestID:  "req-media-preauth-od",
				apiKeyID:   1,
				userID:     101,
				attemptID:  "att-media-1",
				holdAmount: 0.01,
				ownerToken: 1,
			},
			ownerToken: 1,
		}
		preauthWallet.finalizeRes = LiveBalanceResult{
			Outcome:          LiveBalanceOutcomeApplied,
			State:            LiveBalanceAttemptFinalized,
			AvailableBalance: -9.0,
			ReservedAmount:   0.01,
			ActualAmount:     10.0,
		}
		mediaRepo := &p0SecMediaBillingRepoStub{
			applyRes: &UsageBillingApplyResult{
				Applied:                    true,
				BalanceFinalizationPending: true,
			},
		}
		openaiSvc := &OpenAIGatewayService{
			mediaBillingJobs: mediaRepo,
			usageLogRepo:     &p0SecUsageLogRepoStub{},
			subsiteService:   subSvc,
		}
		mediaJob := &MediaBillingJob{
			ID:      "media_preauth_od",
			Kind:    MediaBillingKindImage,
			UserID:  101,
			GroupID: gid,
			Intent: &MediaBillingIntent{
				Command: UsageBillingCommand{
					RequestID:            "req-media-preauth-od",
					RequestFingerprint:   "fp-media-preauth-od",
					UserID:               101,
					APIKeyID:             1,
					AccountID:            1,
					BalanceCost:          10.0,
					BalancePreauthorized: true,
				},
				Usage: UsageLog{
					RequestID:  "req-media-preauth-od",
					UserID:     101,
					APIKeyID:   1,
					AccountID:  1,
					GroupID:    &gid,
					TotalCost:  1.0,
					ActualCost: 10.0,
					CreatedAt:  time.Now(),
				},
				SubsiteHasFrozenRates: true,
				SubsiteEffectiveRate:  10.0,
				SubsiteFloorRate:      1.0,
				SubsiteSpreadEligible: true,
			},
		}
		// User had $1.00, floor=$1.00, billed=$10.00 -> collected=$1.00 <= floor=$1.00 -> 0 commission!
		require.NoError(t, openaiSvc.settleMediaBillingJob(ctx, mediaJob, mediaGuard))
		require.Len(t, repo.credits, 1, "media preauth overdraft collecting <= floor must not credit commission")

		// 5) End-to-end cached content charge with PREAUTH=true partial overdraft:
		// User had $4.00, held $0.01, billed $10.00 (floor=$1.00) -> walletAfter = -$6.00 -> collected=$4.00 -> spread=$3.00.
		preauthWallet.finalizeRes = LiveBalanceResult{
			Outcome:          LiveBalanceOutcomeApplied,
			State:            LiveBalanceAttemptFinalized,
			AvailableBalance: -6.0,
			ReservedAmount:   0.01,
			ActualAmount:     10.0,
		}
		ccReqID := GeminiCachedContentUsageRequestIDPrefix + "preauth-od"
		ccGuard := &BalancePreauthorizationGuard{
			core: &balancePreauthorizationGuardCore{
				service:    preauthSvc,
				requestID:  ccReqID,
				apiKeyID:   1,
				userID:     101,
				attemptID:  "att-cc-1",
				holdAmount: 0.01,
				ownerToken: 1,
			},
			ownerToken: 1,
		}
		gwSvc := &GatewayService{
			usageBillingRepo: &p0SecUsageBillingRepoStub{
				res: &UsageBillingApplyResult{
					Applied:                    true,
					BalanceFinalizationPending: true,
				},
			},
			usageLogRepo:   &p0SecUsageLogRepoStub{},
			subsiteService: subSvc,
		}
		require.NoError(t, gwSvc.ApplyCachedContentCharge(ContextWithBalancePreauthorizationGuard(ctx, ccGuard), &MediaBillingIntent{
			Command: UsageBillingCommand{
				RequestID:            ccReqID,
				RequestFingerprint:   "fp-cc-preauth-od",
				UserID:               101,
				APIKeyID:             1,
				AccountID:            1,
				BalanceCost:          10.0,
				BalancePreauthorized: true,
			},
			Usage: UsageLog{
				RequestID:  ccReqID,
				UserID:     101,
				APIKeyID:   1,
				AccountID:  1,
				GroupID:    &gid,
				TotalCost:  1.0,
				ActualCost: 10.0,
				CreatedAt:  time.Now(),
			},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  10.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: true,
		}))
		require.Len(t, repo.credits, 2)
		require.True(t, repo.credits[1].BilledAmount.Equal(decimal.NewFromInt(4)))
		require.True(t, repo.credits[1].PlatformCost.Equal(decimal.NewFromInt(1)))
		require.True(t, repo.credits[1].SpreadAmount.Equal(decimal.NewFromInt(3)), "cached content preauth overdraft must cap spread at collected(4)-floor(1)=3")

		// 6) Unfinalized BalanceFinalizationPending without CollectedAmount must fail closed (0 commission),
		// never falling through to uncapped nil.
		pendingNoCollection := &UsageBillingApplyResult{
			Applied:                    true,
			BalanceFinalizationPending: true,
		}
		pendingCollected := resolveSubsiteSpreadCollectedAmount(pendingNoCollection, 100.0, false)
		require.NotNil(t, pendingCollected)
		require.Equal(t, 0.0, *pendingCollected)

		// 7) Gateway preauth retry (Applied=false, BalanceFinalizationPending=true) still settles
		// capped spread once guard.Finalize succeeds; a subsequent duplicate (BalanceFinalizationPending=false) does not.
		preauthWallet.finalizeRes = LiveBalanceResult{
			Outcome:          LiveBalanceOutcomeIdempotent,
			State:            LiveBalanceAttemptFinalized,
			AvailableBalance: -96.0,
			ReservedAmount:   0.01,
			ActualAmount:     100.0,
		}
		retryGuard := &BalancePreauthorizationGuard{
			core: &balancePreauthorizationGuardCore{
				service:    preauthSvc,
				requestID:  "req-preauth-retry-1",
				apiKeyID:   1,
				userID:     101,
				attemptID:  "att-retry-1",
				holdAmount: 0.01,
				ownerToken: 1,
			},
			ownerToken: 1,
		}
		appliedRetry, err := applyUsageBilling(ContextWithBalancePreauthorizationGuard(ctx, retryGuard), "req-preauth-retry-1", &UsageLog{
			RequestID:  "req-preauth-retry-1",
			UserID:     101,
			GroupID:    &gid,
			TotalCost:  1.0,
			ActualCost: 100.0,
			CreatedAt:  time.Now(),
		}, &postUsageBillingParams{
			Cost:                  &CostBreakdown{TotalCost: 1.0, ActualCost: 100.0},
			User:                  &User{ID: 101, SubsiteID: &subID},
			APIKey:                &APIKey{ID: 1, UserID: 101, GroupID: &gid},
			Account:               &Account{ID: 1},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  100.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: true,
		}, &billingDeps{
			deferredService: &DeferredService{},
			subsiteService:  subSvc,
		}, &p0SecUsageBillingRepoStub{
			res: &UsageBillingApplyResult{
				Applied:                    false,
				BalanceFinalizationPending: true,
			},
		})
		require.NoError(t, err)
		require.False(t, appliedRetry)
		require.Len(t, repo.credits, 3)
		require.True(t, repo.credits[2].BilledAmount.Equal(decimal.NewFromInt(4)))
		require.True(t, repo.credits[2].SpreadAmount.Equal(decimal.NewFromInt(3)), "preauth retry must settle capped spread collected(4)-floor(1)=3")

		// Duplicate after finalization completed (BalanceFinalizationPending=false) must not call SettleConsumptionSpread again.
		deltasBeforeDup := len(repo.hourlyDeltas)
		dupGuard := &BalancePreauthorizationGuard{
			core: &balancePreauthorizationGuardCore{
				service:    preauthSvc,
				requestID:  "req-preauth-retry-1",
				apiKeyID:   1,
				userID:     101,
				attemptID:  "att-retry-1",
				holdAmount: 0.01,
				ownerToken: 1,
			},
			ownerToken: 1,
		}
		appliedDup, err := applyUsageBilling(ContextWithBalancePreauthorizationGuard(ctx, dupGuard), "req-preauth-retry-1", &UsageLog{
			RequestID:  "req-preauth-retry-1",
			UserID:     101,
			GroupID:    &gid,
			TotalCost:  1.0,
			ActualCost: 100.0,
			CreatedAt:  time.Now(),
		}, &postUsageBillingParams{
			Cost:                  &CostBreakdown{TotalCost: 1.0, ActualCost: 100.0},
			User:                  &User{ID: 101, SubsiteID: &subID},
			APIKey:                &APIKey{ID: 1, UserID: 101, GroupID: &gid},
			Account:               &Account{ID: 1},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  100.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: true,
		}, &billingDeps{
			deferredService: &DeferredService{},
			subsiteService:  subSvc,
		}, &p0SecUsageBillingRepoStub{
			res: &UsageBillingApplyResult{
				Applied:                    false,
				BalanceFinalizationPending: false,
			},
		})
		require.NoError(t, err)
		require.False(t, appliedDup)
		require.Len(t, repo.credits, 3)
		require.Equal(t, deltasBeforeDup, len(repo.hourlyDeltas))
	})

	t.Run("partial-user gateway, prepared media/cached-content, and floor-rate cached-content charges set SyncBalanceForSubsiteSpread accurately", func(t *testing.T) {
		repo, subSvc := newFixture()
		repo.userSubsiteIDs = map[int64]*int64{101: &subID}

		// 1) Gateway applyUsageBilling with partial User{ID: 101} (SubsiteID/Email/Role unset)
		// resolves subsite via GetUserSubsiteIDCached and enables SyncBalanceForSubsiteSpread.
		var capturedPartial *UsageBillingCommand
		_, err := applyUsageBilling(ctx, "req-partial-subsite-user", &UsageLog{
			RequestID:  "req-partial-subsite-user",
			UserID:     101,
			GroupID:    &gid,
			TotalCost:  1.0,
			ActualCost: 10.0,
			CreatedAt:  time.Now(),
		}, &postUsageBillingParams{
			Cost:    &CostBreakdown{TotalCost: 1.0, ActualCost: 10.0},
			User:    &User{ID: 101},
			APIKey:  &APIKey{ID: 1, UserID: 101, GroupID: &gid},
			Account: &Account{ID: 1},
		}, &billingDeps{
			deferredService: &DeferredService{},
			subsiteService:  subSvc,
		}, &p0SecCapturingUsageBillingRepo{
			onApply: func(cmd *UsageBillingCommand) {
				cp := *cmd
				capturedPartial = &cp
			},
		})
		require.NoError(t, err)
		require.NotNil(t, capturedPartial)
		require.True(t, capturedPartial.SyncBalanceForSubsiteSpread, "partial User belonging to a subsite must opt into synchronous deduction")

		// Loaded main-site user (SubsiteID=nil, Email set) stays on merge settlement.
		var capturedMain *UsageBillingCommand
		_, err = applyUsageBilling(ctx, "req-loaded-main-user", &UsageLog{
			RequestID:  "req-loaded-main-user",
			UserID:     202,
			GroupID:    &gid,
			TotalCost:  1.0,
			ActualCost: 10.0,
			CreatedAt:  time.Now(),
		}, &postUsageBillingParams{
			Cost:    &CostBreakdown{TotalCost: 1.0, ActualCost: 10.0},
			User:    &User{ID: 202, Email: "main@example.com"},
			APIKey:  &APIKey{ID: 2, UserID: 202, GroupID: &gid},
			Account: &Account{ID: 1},
		}, &billingDeps{
			deferredService: &DeferredService{},
			subsiteService:  subSvc,
		}, &p0SecCapturingUsageBillingRepo{
			onApply: func(cmd *UsageBillingCommand) {
				cp := *cmd
				capturedMain = &cp
			},
		})
		require.NoError(t, err)
		require.NotNil(t, capturedMain)
		require.False(t, capturedMain.SyncBalanceForSubsiteSpread, "loaded main-site user must keep merge settlement enabled")

		// 2) capturePreparedMediaUsage and capturePreparedCachedContentCharge propagate SubsiteSpreadEligible
		// into buildUsageBillingCommand at prepare time.
		mediaCap := &preparedMediaUsage{}
		require.True(t, capturePreparedMediaUsage(
			context.WithValue(ctx, preparedMediaUsageKey{}, mediaCap),
			&UsageLog{RequestID: "req-prep-media", UserID: 101, APIKeyID: 1, AccountID: 1, GroupID: &gid, ActualCost: 5.0},
			&OpenAIRecordUsageInput{User: &User{ID: 101}, APIKey: &APIKey{ID: 1, UserID: 101, GroupID: &gid}, Account: &Account{ID: 1}},
			&CostBreakdown{TotalCost: 1.0, ActualCost: 5.0},
			1.0, false, true, 5.0, 1.0, true, nil,
		))
		require.NotNil(t, mediaCap.intent)
		require.True(t, mediaCap.intent.Command.SyncBalanceForSubsiteSpread)

		ccCap := &preparedCachedContentCharge{}
		ccReqPrep := GeminiCachedContentUsageRequestIDPrefix + "prep-1"
		require.True(t, capturePreparedCachedContentCharge(
			context.WithValue(ctx, preparedCachedContentChargeKey{}, ccCap),
			&UsageLog{RequestID: ccReqPrep, UserID: 101, APIKeyID: 1, AccountID: 1, GroupID: &gid, ActualCost: 5.0},
			&recordUsageCoreInput{Result: &ForwardResult{RequestID: ccReqPrep}, User: &User{ID: 101}, APIKey: &APIKey{ID: 1, UserID: 101, GroupID: &gid}, Account: &Account{ID: 1}},
			&CostBreakdown{TotalCost: 1.0, ActualCost: 5.0},
			1.0, false, true, 5.0, 1.0, true, nil,
		))
		require.NotNil(t, ccCap.intent)
		require.True(t, ccCap.intent.Command.SyncBalanceForSubsiteSpread)

		// 3) ApplyCachedContentCharge sets SyncBalanceForSubsiteSpread=true for floor-rate
		// (SubsiteHasFrozenRates=true, SubsiteSpreadEligible=false) subsite users while keeping main-site users false.
		var capturedCCSub, capturedCCMain *UsageBillingCommand
		gwSub := &GatewayService{
			usageBillingRepo: &p0SecCapturingUsageBillingRepo{onApply: func(cmd *UsageBillingCommand) {
				cp := *cmd
				capturedCCSub = &cp
			}},
			usageLogRepo:   &p0SecUsageLogRepoStub{},
			subsiteService: subSvc,
		}
		ccFloorReq := GeminiCachedContentUsageRequestIDPrefix + "floor-sub"
		require.NoError(t, gwSub.ApplyCachedContentCharge(ctx, &MediaBillingIntent{
			Command:               UsageBillingCommand{RequestID: ccFloorReq, UserID: 101, APIKeyID: 1, AccountID: 1, BalanceCost: 2.0},
			Usage:                 UsageLog{RequestID: ccFloorReq, UserID: 101, APIKeyID: 1, AccountID: 1, GroupID: &gid, TotalCost: 2.0, ActualCost: 2.0, CreatedAt: time.Now()},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  1.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: false,
		}))
		require.NotNil(t, capturedCCSub)
		require.True(t, capturedCCSub.SyncBalanceForSubsiteSpread)

		gwMain := &GatewayService{
			usageBillingRepo: &p0SecCapturingUsageBillingRepo{onApply: func(cmd *UsageBillingCommand) {
				cp := *cmd
				capturedCCMain = &cp
			}},
			usageLogRepo:   &p0SecUsageLogRepoStub{},
			subsiteService: subSvc,
		}
		ccMainReq := GeminiCachedContentUsageRequestIDPrefix + "floor-main"
		require.NoError(t, gwMain.ApplyCachedContentCharge(ctx, &MediaBillingIntent{
			Command:               UsageBillingCommand{RequestID: ccMainReq, UserID: 202, APIKeyID: 2, AccountID: 1, BalanceCost: 2.0},
			Usage:                 UsageLog{RequestID: ccMainReq, UserID: 202, APIKeyID: 2, AccountID: 1, GroupID: &gid, TotalCost: 2.0, ActualCost: 2.0, CreatedAt: time.Now()},
			SubsiteHasFrozenRates: false,
		}))
		require.NotNil(t, capturedCCMain)
		require.False(t, capturedCCMain.SyncBalanceForSubsiteSpread)
	})
}

// --- P0-5 Negative Token Clamping Tests ---

func TestP0_5_NegativeTokensClampedToZero(t *testing.T) {
	t.Run("BillingService clamps negative UsageTokens to non-negative costs", func(t *testing.T) {
		svc := NewBillingService(nil, nil)
		bd, err := svc.CalculateCost("claude-sonnet-4-5", UsageTokens{
			InputTokens:           -1000,
			OutputTokens:          -500,
			CacheCreationTokens:   -200,
			CacheReadTokens:       -300,
			CacheCreation5mTokens: -100,
			CacheCreation1hTokens: -100,
			ImageInputTokens:      -50,
			ImageOutputTokens:     -50,
		}, 1.0)
		require.NoError(t, err)
		require.Equal(t, 0.0, bd.InputCost)
		require.Equal(t, 0.0, bd.OutputCost)
		require.Equal(t, 0.0, bd.CacheCreationCost)
		require.Equal(t, 0.0, bd.CacheReadCost)
		require.Equal(t, 0.0, bd.TotalCost)
		require.Equal(t, 0.0, bd.ActualCost)

		// Mixed negative output + positive input: negative output must NOT offset positive input cost.
		bdMixed, err := svc.CalculateCost("claude-sonnet-4-5", UsageTokens{
			InputTokens:  1000,
			OutputTokens: -100000,
		}, 1.0)
		require.NoError(t, err)
		require.Greater(t, bdMixed.InputCost, 0.0)
		require.Equal(t, 0.0, bdMixed.OutputCost)
		require.Equal(t, bdMixed.InputCost, bdMixed.TotalCost)
		require.Equal(t, bdMixed.InputCost, bdMixed.ActualCost)
	})

	t.Run("Anthropic passthrough non-streaming and SSE clamp negative tokens to zero", func(t *testing.T) {
		body := []byte(`{"usage":{"input_tokens":-10,"output_tokens":-20,"cache_creation_input_tokens":-30,"cache_read_input_tokens":-40,"cache_creation":{"ephemeral_5m_input_tokens":-5,"ephemeral_1h_input_tokens":-6}}}`)
		u := parseClaudeUsageFromResponseBody(body)
		require.Equal(t, 0, u.InputTokens)
		require.Equal(t, 0, u.OutputTokens)
		require.Equal(t, 0, u.CacheCreationInputTokens)
		require.Equal(t, 0, u.CacheReadInputTokens)
		require.Equal(t, 0, u.CacheCreation5mTokens)
		require.Equal(t, 0, u.CacheCreation1hTokens)

		sseUsage := &ClaudeUsage{}
		parseSSEUsagePassthrough(`{"type":"message_start","message":{"usage":{"input_tokens":-100,"output_tokens":-5,"cache_creation_input_tokens":-1,"cache_read_input_tokens":-2,"cache_creation":{"ephemeral_5m_input_tokens":-3,"ephemeral_1h_input_tokens":-4}}}}`, sseUsage)
		parseSSEUsagePassthrough(`{"type":"message_delta","usage":{"input_tokens":-50,"output_tokens":-200,"cache_creation_input_tokens":-7,"cache_read_input_tokens":-8}}`, sseUsage)
		require.Equal(t, 0, sseUsage.InputTokens)
		require.Equal(t, 0, sseUsage.OutputTokens)
		require.Equal(t, 0, sseUsage.CacheCreationInputTokens)
		require.Equal(t, 0, sseUsage.CacheReadInputTokens)
		require.Equal(t, 0, sseUsage.CacheCreation5mTokens)
		require.Equal(t, 0, sseUsage.CacheCreation1hTokens)
	})

	t.Run("OpenAI usage clamps negative tokens before actualInputTokens subtraction and billing", func(t *testing.T) {
		u := OpenAIUsage{
			InputTokens:              100,
			OutputTokens:             -500,
			CacheReadInputTokens:     -300,
			CacheCreationInputTokens: -200,
			ImageInputTokens:         -10,
			ImageCacheReadTokens:     -20,
			ImageOutputTokens:        -30,
		}
		clampNonNegativeOpenAIUsage(&u)
		require.Equal(t, 100, u.InputTokens)
		require.Equal(t, 0, u.OutputTokens)
		require.Equal(t, 0, u.CacheReadInputTokens)
		require.Equal(t, 0, u.CacheCreationInputTokens)
		require.Equal(t, 0, u.ImageInputTokens)
		require.Equal(t, 0, u.ImageCacheReadTokens)
		require.Equal(t, 0, u.ImageOutputTokens)

		// End-to-end OpenAIGatewayService.RecordUsage check: negative CacheReadInputTokens
		// must NOT inflate actualInputTokens (100 - (-300) = 400) or produce negative cost.
		usageLogRepo := &p0SecUsageLogRepoStub{}
		var capturedCmd *UsageBillingCommand
		billingRepo := &p0SecCapturingUsageBillingRepo{
			onApply: func(cmd *UsageBillingCommand) {
				cp := *cmd
				capturedCmd = &cp
			},
		}
		gid := int64(50)
		openaiSvc := &OpenAIGatewayService{
			billingService:   NewBillingService(nil, nil),
			usageLogRepo:     usageLogRepo,
			usageBillingRepo: billingRepo,
			deferredService:  &DeferredService{},
		}
		err := openaiSvc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "req-openai-neg-tok",
				Model:     "gpt-4o",
				Usage: OpenAIUsage{
					InputTokens:              100,
					OutputTokens:             -500,
					CacheReadInputTokens:     -300,
					CacheCreationInputTokens: -200,
				},
			},
			APIKey:  &APIKey{ID: 1, UserID: 10, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformOpenAI, RateMultiplier: 1.0}},
			User:    &User{ID: 10, Balance: 100},
			Account: &Account{ID: 1, Platform: PlatformOpenAI},
		})
		require.NoError(t, err)
		require.Len(t, usageLogRepo.logs, 1)
		require.Equal(t, 100, usageLogRepo.logs[0].InputTokens)
		require.Equal(t, 0, usageLogRepo.logs[0].OutputTokens)
		require.Equal(t, 0, usageLogRepo.logs[0].CacheReadTokens)
		require.Equal(t, 0, usageLogRepo.logs[0].CacheCreationTokens)
		require.GreaterOrEqual(t, usageLogRepo.logs[0].TotalCost, 0.0)
		require.GreaterOrEqual(t, usageLogRepo.logs[0].ActualCost, 0.0)
		require.NotNil(t, capturedCmd)
		require.Equal(t, 100, capturedCmd.InputTokens)
		require.Equal(t, 0, capturedCmd.OutputTokens)
		require.GreaterOrEqual(t, capturedCmd.BalanceCost, 0.0)
	})

	t.Run("non-passthrough Anthropic SSE and OpenAI GJSON clamp negative tokens without wiping message_start", func(t *testing.T) {
		gw := &GatewayService{}
		sseUsage := &ClaudeUsage{}
		p1 := gw.extractSSEUsagePatch(map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"usage": map[string]any{
					"input_tokens":                float64(1000),
					"output_tokens":               float64(-5),
					"cache_creation_input_tokens": float64(-10),
					"cache_read_input_tokens":     float64(-20),
				},
			},
		})
		mergeSSEUsagePatch(sseUsage, p1)
		require.Equal(t, 1000, sseUsage.InputTokens)
		require.Equal(t, 0, sseUsage.OutputTokens)
		require.Equal(t, 0, sseUsage.CacheCreationInputTokens)
		require.Equal(t, 0, sseUsage.CacheReadInputTokens)

		// Negative input_tokens in message_delta clamps to 0 and must NOT wipe valid message_start input_tokens.
		p2 := gw.extractSSEUsagePatch(map[string]any{
			"type": "message_delta",
			"usage": map[string]any{
				"input_tokens":  float64(-50),
				"output_tokens": float64(-200),
			},
		})
		mergeSSEUsagePatch(sseUsage, p2)
		require.Equal(t, 1000, sseUsage.InputTokens, "negative message_delta input_tokens must not wipe message_start input_tokens")
		require.Equal(t, 0, sseUsage.OutputTokens)

		// openAIUsageFromGJSON clamps negative input/output/image tokens before reasoning adjustments.
		parsed := gjson.Parse(`{"input_tokens":-100,"output_tokens":-200,"total_tokens":-50,"output_tokens_details":{"image_tokens":-15,"reasoning_tokens":50}}`)
		ou, ok := openAIUsageFromGJSON(parsed)
		require.True(t, ok)
		require.Equal(t, 0, ou.InputTokens)
		require.GreaterOrEqual(t, ou.OutputTokens, 0)
		require.Equal(t, 0, ou.ImageOutputTokens)
	})
}

type p0SecPreauthWalletStub struct {
	finalizeRes LiveBalanceResult
	refundRes   LiveBalanceResult
}

func (w *p0SecPreauthWalletStub) AuthorizeLiveBalance(_ context.Context, _ int64, _ string, _, _ float64) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}

func (w *p0SecPreauthWalletStub) TopUpLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}

func (w *p0SecPreauthWalletStub) FinalizeLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	return w.finalizeRes, nil
}

func (w *p0SecPreauthWalletStub) RefundLiveBalance(_ context.Context, _ int64, _ string) (LiveBalanceResult, error) {
	return w.refundRes, nil
}

type p0SecPreauthRepoStub struct{}

func (r *p0SecPreauthRepoStub) PrepareBalancePreauthorization(_ context.Context, _ *BalancePreauthorizationCommand) (*BalancePreauthorizationRecord, error) {
	return nil, nil
}

func (r *p0SecPreauthRepoStub) MarkBalancePreauthorizationAuthorized(_ context.Context, _ string, _ int64) error {
	return nil
}

func (r *p0SecPreauthRepoStub) BeginBalancePreauthorizationFinalization(_ context.Context, _ string, _ int64, _ float64, _ string) error {
	return nil
}

func (r *p0SecPreauthRepoStub) CompleteBalancePreauthorizationSettlement(_ context.Context, _ string, _ int64) error {
	return nil
}

func (r *p0SecPreauthRepoStub) BeginBalancePreauthorizationRefund(_ context.Context, _ string, _ int64) error {
	return nil
}

func (r *p0SecPreauthRepoStub) CompleteBalancePreauthorizationRefund(_ context.Context, _ string, _ int64) error {
	return nil
}

type p0SecCapturingUsageBillingRepo struct {
	UsageBillingRepository
	onApply func(*UsageBillingCommand)
}

func (r *p0SecCapturingUsageBillingRepo) Apply(_ context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	if r.onApply != nil && cmd != nil {
		r.onApply(cmd)
	}
	return &UsageBillingApplyResult{Applied: true}, nil
}

// --- P1-4 Alipay / EasyPay Equal-Amount Partial Refund RefID Collision Tests ---

func TestP1_4_BuildSubsiteRefundReversalRefID_InstallmentDisambiguatesConstantProviderID(t *testing.T) {
	// EasyPay & legacy Alipay return constant order/trade ID across multiple partial refunds.
	p1 := &RefundPlan{
		OrderID:       888,
		Order:         &dbent.PaymentOrder{ID: 888, Amount: 100},
		RefundAmount:  50,
		RefundEventID: "2026120222001400001",
		InstallmentID: "rf-888-inst-1",
	}
	p2 := &RefundPlan{
		OrderID:             888,
		Order:               &dbent.PaymentOrder{ID: 888, Amount: 100},
		RefundAmount:        50,
		PriorRefundedAmount: 50,
		RefundEventID:       "2026120222001400001",
		InstallmentID:       "rf-888-inst-2",
	}
	id1 := buildSubsiteRefundReversalRefID(p1)
	id2 := buildSubsiteRefundReversalRefID(p2)
	require.NotEqual(t, id1, id2, "two equal-amount partial refunds with same provider RefundEventID must get distinct refIDs via InstallmentID")
	require.Equal(t, id1, buildSubsiteRefundReversalRefID(p1), "replay of same installment must remain idempotent")
	require.Contains(t, id1, "rf-888-inst-1")
	require.Contains(t, id2, "rf-888-inst-2")

	// Alipay returns outRequestNo == InstallmentID -> distinct and non-redundant.
	pAli1 := &RefundPlan{OrderID: 889, RefundAmount: 50, RefundEventID: "rf-889-1", InstallmentID: "rf-889-1"}
	pAli2 := &RefundPlan{OrderID: 889, RefundAmount: 50, RefundEventID: "rf-889-2", InstallmentID: "rf-889-2"}
	require.NotEqual(t, buildSubsiteRefundReversalRefID(pAli1), buildSubsiteRefundReversalRefID(pAli2))
	require.Equal(t, "refund:order:889:inst:rf-889-1:delta:50.0000", buildSubsiteRefundReversalRefID(pAli1))

	// Very long provider event/installment IDs stay within VARCHAR(160).
	pLong1 := &RefundPlan{OrderID: 890, RefundAmount: 50, RefundEventID: strings.Repeat("e", 120), InstallmentID: strings.Repeat("a", 120)}
	pLong2 := &RefundPlan{OrderID: 890, RefundAmount: 50, RefundEventID: strings.Repeat("e", 120), InstallmentID: strings.Repeat("b", 120)}
	l1 := buildSubsiteRefundReversalRefID(pLong1)
	l2 := buildSubsiteRefundReversalRefID(pLong2)
	require.LessOrEqual(t, len(l1), 160)
	require.LessOrEqual(t, len(l2), 160)
	require.NotEqual(t, l1, l2)
}
