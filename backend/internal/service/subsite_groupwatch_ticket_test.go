//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/stretchr/testify/require"
)

func makeTestPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 32, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

type subsiteWatchBatchRepo struct {
	gwSubsiteRepoStub
	batchErr        error
	listConfigsErr  error
	upsertErr       error
	userSubsiteErr  error
	primaryDomains  map[int64]string
	batchUpsertHits int
}

func (r *subsiteWatchBatchRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	if dom, ok := r.primaryDomains[subsiteID]; ok {
		return dom, nil
	}
	return "", ErrSubsiteDomainNotFound
}

func (r *subsiteWatchBatchRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if r.userSubsiteErr != nil {
		return nil, r.userSubsiteErr
	}
	return r.userSubsite[userID], nil
}

func (r *subsiteWatchBatchRepo) ListGroupConfigsBySubsiteID(ctx context.Context, subsiteID int64) ([]SubsiteGroupConfig, error) {
	if r.listConfigsErr != nil {
		return nil, r.listConfigsErr
	}
	return r.advSubsiteRepo.ListGroupConfigsBySubsiteID(ctx, subsiteID)
}

func (r *subsiteWatchBatchRepo) UpsertGroupConfig(_ context.Context, cfg *SubsiteGroupConfig) error {
	if r.upsertErr != nil {
		return r.upsertErr
	}
	if cfg.UpdatedAt.IsZero() {
		cfg.UpdatedAt = time.Now().UTC()
	}
	if r.groupConfigs == nil {
		r.groupConfigs = make(map[int64][]SubsiteGroupConfig)
	}
	list := r.groupConfigs[cfg.SubsiteID]
	replaced := false
	for i := range list {
		if list[i].GroupID == cfg.GroupID {
			list[i] = *cfg
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, *cfg)
	}
	r.groupConfigs[cfg.SubsiteID] = list
	return nil
}

func (r *subsiteWatchBatchRepo) BatchUpsertGroupConfigs(ctx context.Context, cfgs []*SubsiteGroupConfig) error {
	r.batchUpsertHits++
	if r.batchErr != nil {
		return r.batchErr
	}
	now := time.Now().UTC()
	for _, cfg := range cfgs {
		if cfg.UpdatedAt.IsZero() {
			cfg.UpdatedAt = now
		}
		if err := r.UpsertGroupConfig(ctx, cfg); err != nil {
			return err
		}
	}
	return nil
}

func (r *subsiteWatchBatchRepo) BatchUpdateGroupSubsiteDistribution(_ context.Context, _ []SubsiteDistributableGroupBatchUpdateItem) error {
	return nil
}

type panickingSubsitePriceNotifier struct {
	calls int
}

func (p *panickingSubsitePriceNotifier) NotifySubsiteGroupPriceChanged(_ context.Context, _ SubsiteGroupPriceChangeInput) {
	p.calls++
	panic("simulated notifier panic")
}

func TestSubsiteGroupPriceChange_SingleAndBatchIsolationAndNoFloorLeak(t *testing.T) {
	ctx := context.Background()
	subAID := int64(10)
	subBID := int64(20)
	gid77 := int64(77)
	gid78 := int64(78)
	gid79 := int64(79)
	discountedFloor := 0.70

	gwRepo := newMemoryGroupWatchRepo()
	// All 4 users subscribe to groups 77, 78, 79:
	// - 100: main-site user (subsite_id = nil)
	// - 201: Subsite A authorized user
	// - 202: Subsite A unauthorized user (not in GetAvailableGroups)
	// - 301: Subsite B authorized user
	subs := []GroupWatchSubscriber{
		{UserID: 100, Email: "main@example.test", Username: "mainuser", Role: RoleUser},
		{UserID: 201, Email: "suba-ok@example.test", Username: "suba_ok", Role: RoleUser},
		{UserID: 202, Email: "suba-denied@example.test", Username: "suba_denied", Role: RoleUser},
		{UserID: 301, Email: "subb-ok@example.test", Username: "subb_ok", Role: RoleUser},
	}
	gwRepo.subscribers[gid77] = subs
	gwRepo.subscribers[gid78] = subs
	gwRepo.subscribers[gid79] = subs

	authz := &stubGroupWatchAuthorizer{
		byUser: map[int64][]Group{
			100: {{ID: gid77, Name: "Platform Raw Pool"}, {ID: gid78, Name: "Platform Pool 78"}, {ID: gid79, Name: "Platform Pool 79"}},
			201: {{ID: gid77, Name: "SubA VIP"}, {ID: gid78, Name: "SubA Steady"}, {ID: gid79, Name: "SubA Off"}},
			// 202 intentionally omitted -> unauthorized
			301: {{ID: gid77, Name: "SubB Alias"}, {ID: gid78, Name: "SubB 78"}, {ID: gid79, Name: "SubB 79"}},
		},
	}

	subA := &Subsite{ID: subAID, OwnerUserID: 1, Status: SubsiteStatusActive, SiteName: "SubA", MaxMarkupRatio: 4.0}
	subB := &Subsite{ID: subBID, OwnerUserID: 2, Status: SubsiteStatusActive, SiteName: "SubB", MaxMarkupRatio: 4.0}
	repo := &subsiteWatchBatchRepo{
		gwSubsiteRepoStub: gwSubsiteRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{subAID: subA, subBID: subB},
				distGroups: []SubsiteDistributableGroup{
					{ID: gid77, Name: "Platform Raw Pool", Platform: PlatformAnthropic, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &discountedFloor},
					{ID: gid78, Name: "Platform Pool 78", Platform: PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &discountedFloor},
					{ID: gid79, Name: "Platform Pool 79", Platform: PlatformGemini, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &discountedFloor},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subAID: {
						{SubsiteID: subAID, GroupID: gid77, Enabled: true, DisplayName: "SubA VIP", RateMultiplier: 1.50},
						{SubsiteID: subAID, GroupID: gid78, Enabled: true, DisplayName: "SubA Steady", RateMultiplier: 1.80},
						// gid79 intentionally disabled initially
						{SubsiteID: subAID, GroupID: gid79, Enabled: false, DisplayName: "SubA Off", RateMultiplier: 0.70},
					},
					subBID: {
						{SubsiteID: subBID, GroupID: gid77, Enabled: true, DisplayName: "SubB Alias", RateMultiplier: 2.00},
					},
				},
				userSubsite: map[int64]*int64{
					100: nil,
					201: &subAID,
					202: &subAID,
					301: &subBID,
				},
			},
		},
		primaryDomains: map[int64]string{
			subAID: "suba.example.test",
			subBID: "subb.example.test",
		},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	gwSvc := NewGroupWatchService(gwRepo, nil, authz, nil, nil)
	gwSvc.SetSubsiteService(subSvc)
	gwSvc.syncDispatch = true
	push := &recordingPushNotifier{}
	gwSvc.SetPushNotifier(push)

	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetGroupPriceChangeNotifier(gwSvc)

	// 1) Single update: SubA raises gid77 retail rate 1.50 -> 2.10.
	updated, err := consoleSvc.UpdateOwnerGroup(ctx, subA, gid77, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "SubA VIP",
		RateMultiplier: 2.10,
	})
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.InDelta(t, 2.10, updated.RateMultiplier, 1e-9)

	require.Len(t, gwRepo.notifications, 1, "only authorized subscriber of SubA must be notified")
	n := gwRepo.notifications[0]
	require.Equal(t, int64(201), n.UserID)
	require.Equal(t, gid77, n.GroupID)
	require.Equal(t, GroupWatchEventPriceChanged, n.EventType)
	require.Contains(t, n.Title, "SubA VIP")
	require.NotContains(t, n.Title, "Platform Raw Pool")
	require.Contains(t, n.Content, "1.50x → 2.10x")
	require.NotContains(t, n.Content, "0.70")
	require.NotContains(t, n.Content, "0.7")
	require.Equal(t, "1.5", n.Metadata["old_rate"])
	require.Equal(t, "2.1", n.Metadata["new_rate"])
	require.Equal(t, "subsite", n.Metadata["scope"])
	require.Len(t, push.pushes, 1)
	require.Equal(t, int64(201), push.pushes[0].userID)

	// 2) Same rate update (only description/display_name change) MUST NOT emit duplicate notification.
	_, err = consoleSvc.UpdateOwnerGroup(ctx, subA, gid77, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "SubA VIP Pro",
		Description:    "updated desc",
		RateMultiplier: 2.10,
	})
	require.NoError(t, err)
	require.Len(t, gwRepo.notifications, 1, "unchanged rate must not notify")

	// 3) Enabling previously disabled gid79 MUST NOT emit a diff against hidden wholesale floor 0.70.
	_, err = consoleSvc.UpdateOwnerGroup(ctx, subA, gid79, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "SubA Newly Enabled",
		RateMultiplier: 1.90,
	})
	require.NoError(t, err)
	require.Len(t, gwRepo.notifications, 1, "enabling a previously disabled group must not leak hidden floor rate")

	// 4) Batch update: gid77 drops 2.10 -> 1.60 (notifies), gid78 unchanged 1.80 -> 1.80 (silent), gid79 disabled with rate change (silent).
	err = consoleSvc.BatchUpdateOwnerGroups(ctx, subA, []SubsiteOwnerGroupBatchUpdateItem{
		{GroupID: gid77, Enabled: true, DisplayName: "SubA VIP Pro", RateMultiplier: 1.60},
		{GroupID: gid78, Enabled: true, DisplayName: "SubA Steady", RateMultiplier: 1.80},
		{GroupID: gid79, Enabled: false, DisplayName: "SubA Newly Enabled", RateMultiplier: 2.40},
	})
	require.NoError(t, err)
	require.Equal(t, 1, repo.batchUpsertHits)
	require.Len(t, gwRepo.notifications, 2, "only enabled changed group in batch should emit notification")
	n2 := gwRepo.notifications[1]
	require.Equal(t, int64(201), n2.UserID)
	require.Equal(t, gid77, n2.GroupID)
	require.Contains(t, n2.Title, "SubA VIP Pro")
	require.Contains(t, n2.Content, "2.10x → 1.60x")
	require.Contains(t, n2.Content, "下调 -0.50x")

	// 5) Failed batch persistence MUST NOT dispatch any notifications.
	repo.batchErr = errors.New("db tx rollback")
	err = consoleSvc.BatchUpdateOwnerGroups(ctx, subA, []SubsiteOwnerGroupBatchUpdateItem{
		{GroupID: gid77, Enabled: true, DisplayName: "SubA VIP Pro", RateMultiplier: 2.50},
	})
	require.Error(t, err)
	require.Len(t, gwRepo.notifications, 2, "failed batch transaction must not notify")
	repo.batchErr = nil

	// 6) Suspended subsite MUST NOT emit retail price notifications.
	subSuspended := *subA
	subSuspended.Status = SubsiteStatusSuspended
	_, err = consoleSvc.UpdateOwnerGroup(ctx, &subSuspended, gid77, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "SubA VIP Pro",
		RateMultiplier: 2.20,
	})
	require.NoError(t, err)
	require.Len(t, gwRepo.notifications, 2, "suspended subsite must not emit price notifications")
}

func TestSubsiteGroupPriceChange_SmallDecimalsAndSafeDisplayNameRewrite(t *testing.T) {
	ctx := context.Background()
	subAID := int64(31)
	gid := int64(91)
	smallFloor := 0.01

	gwRepo := newMemoryGroupWatchRepo()
	gwRepo.subscribers[gid] = []GroupWatchSubscriber{
		{UserID: 401, Email: "sub31@example.test", Username: "sub31_u", Role: RoleUser},
	}
	authz := &stubGroupWatchAuthorizer{
		byUser: map[int64][]Group{
			401: {{ID: gid, Name: "Claude-1"}},
		},
	}
	subA := &Subsite{ID: subAID, OwnerUserID: 3, Status: SubsiteStatusActive, SiteName: "Sub31", MaxMarkupRatio: 10.0}
	repo := &subsiteWatchBatchRepo{
		gwSubsiteRepoStub: gwSubsiteRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{subAID: subA},
				distGroups: []SubsiteDistributableGroup{
					{ID: gid, Name: "1", Platform: PlatformDeepseek, RateMultiplier: 0.02, SubsiteDistributable: true, SubsiteMinRateMultiplier: &smallFloor},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subAID: {
						{SubsiteID: subAID, GroupID: gid, Enabled: true, DisplayName: "Claude-1", RateMultiplier: 0.02},
					},
				},
				userSubsite: map[int64]*int64{401: &subAID},
			},
		},
		primaryDomains: map[int64]string{subAID: "sub31.example.test"},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	gwSvc := NewGroupWatchService(gwRepo, nil, authz, nil, nil)
	gwSvc.SetSubsiteService(subSvc)
	gwSvc.syncDispatch = true

	// 1) Small decimal rate change 0.02 -> 0.024 must NOT collapse to 0.02x -> 0.02x (+0.00x).
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetGroupPriceChangeNotifier(gwSvc)

	_, err := consoleSvc.UpdateOwnerGroup(ctx, subA, gid, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "Claude-1",
		RateMultiplier: 0.024,
	})
	require.NoError(t, err)
	require.Len(t, gwRepo.notifications, 1)
	require.Contains(t, gwRepo.notifications[0].Content, "0.02x → 0.024x")
	require.Contains(t, gwRepo.notifications[0].Content, "上涨 +0.004x")

	// 1b) Sub-4-decimal rate change 0.01996 -> 0.02004 must expand precision so endpoints differ and delta matches.
	repo.groupConfigs[subAID] = []SubsiteGroupConfig{
		{SubsiteID: subAID, GroupID: gid, Enabled: true, DisplayName: "Claude-1", RateMultiplier: 0.01996},
	}
	_, err = consoleSvc.UpdateOwnerGroup(ctx, subA, gid, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "Claude-1",
		RateMultiplier: 0.02004,
	})
	require.NoError(t, err)
	require.Len(t, gwRepo.notifications, 2)
	require.Contains(t, gwRepo.notifications[1].Content, "0.01996x → 0.02004x")
	require.Contains(t, gwRepo.notifications[1].Content, "上涨 +0.00008x")

	// 1c) Fresh subsite with ZERO existing group configs enabling its first group must NOT emit a wholesale-floor diff.
	repo.groupConfigs[subAID] = nil
	_, err = consoleSvc.UpdateOwnerGroup(ctx, subA, gid, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "Claude-1",
		RateMultiplier: 0.05,
	})
	require.NoError(t, err)
	require.Len(t, gwRepo.notifications, 2, "unconfigured group on fresh subsite is hidden by default and must never emit floor diff")

	// 2) Short event GroupName ("1") rewritten to subsite DisplayName ("Claude-1") must NOT corrupt rate digits ("1.50x").
	customized, subURL, ok, err := gwSvc.customizeEventForSubsiteSubscriber(ctx, 401, groupWatchDispatchEvent{
		TargetSubsiteID: subAID,
		GroupID:         gid,
		GroupName:       "1",
		Platform:        PlatformAnthropic,
		PlatformLabel:   "Anthropic",
		EventType:       GroupWatchEventPriceChanged,
		Changes: []GroupPriceChangeItem{{
			Field:   "rate_multiplier",
			Summary: "基础倍率 1.50x → 2.10x（上涨 +0.60x）",
		}},
		Title:    "分组改价：1",
		Content:  "您订阅的分组「1」（Anthropic）发生价格调整：基础倍率 1.50x → 2.10x（上涨 +0.60x）。",
		BarkBody: "1：基础倍率 1.50x → 2.10x（上涨 +0.60x）",
		Metadata: map[string]string{"group_name": "1"},
	}, "https://main.example.test/monitor")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "https://sub31.example.test/monitor", subURL)
	require.Equal(t, "分组改价：Claude-1", customized.Title)
	require.Equal(t, "您订阅的分组「Claude-1」（Anthropic）发生价格调整：基础倍率 1.50x → 2.10x（上涨 +0.60x）。", customized.Content)
	require.Equal(t, "Claude-1：基础倍率 1.50x → 2.10x（上涨 +0.60x）", customized.BarkBody)
}

func TestSubsiteGroupPriceChange_NotificationFailureOrPanicNeverRollsBackPricing(t *testing.T) {
	ctx := context.Background()
	subAID := int64(11)
	gid := int64(88)
	subA := &Subsite{ID: subAID, OwnerUserID: 1, Status: SubsiteStatusActive, SiteName: "SubA", MaxMarkupRatio: 4.0}
	repo := &subsiteWatchBatchRepo{
		gwSubsiteRepoStub: gwSubsiteRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{subAID: subA},
				distGroups: []SubsiteDistributableGroup{
					{ID: gid, Name: "Pool", Platform: PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subAID: {{SubsiteID: subAID, GroupID: gid, Enabled: true, DisplayName: "SubA Pool", RateMultiplier: 1.4}},
				},
				userSubsite: map[int64]*int64{201: &subAID},
			},
		},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// Case A: Panicking notifier must be recovered and pricing write stays committed.
	panicNotifier := &panickingSubsitePriceNotifier{}
	consoleSvc.SetGroupPriceChangeNotifier(panicNotifier)

	view, err := consoleSvc.UpdateOwnerGroup(ctx, subA, gid, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "SubA Pool",
		RateMultiplier: 1.9,
	})
	require.NoError(t, err)
	require.InDelta(t, 1.9, view.RateMultiplier, 1e-9)
	require.Equal(t, 1, panicNotifier.calls)

	// Case B: Subsite lookup failure inside GroupWatch fails closed (zero deliveries) and never fails pricing update.
	gwRepo := newMemoryGroupWatchRepo()
	gwRepo.subscribers[gid] = []GroupWatchSubscriber{{UserID: 201, Role: RoleUser, Email: "u@example.test"}}
	authz := &stubGroupWatchAuthorizer{byUser: map[int64][]Group{201: {{ID: gid, Name: "SubA Pool"}}}}
	repo.userSubsiteErr = errors.New("subsite lookup db down")
	subSvc.InvalidateCaches(ctx)

	gwSvc := NewGroupWatchService(gwRepo, nil, authz, nil, nil)
	gwSvc.SetSubsiteService(subSvc)
	gwSvc.syncDispatch = true
	consoleSvc.SetGroupPriceChangeNotifier(gwSvc)

	view2, err := consoleSvc.UpdateOwnerGroup(ctx, subA, gid, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "SubA Pool",
		RateMultiplier: 2.3,
	})
	require.NoError(t, err)
	require.InDelta(t, 2.3, view2.RateMultiplier, 1e-9)
	require.Empty(t, gwRepo.notifications, "subsite lookup error must fail closed without leaking notifications")
}

func TestSubsiteConsoleTicketAttachmentValidation_RejectsSVGAndPolyglotAndOversized(t *testing.T) {
	ctx := context.Background()
	subA := &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive}

	repo := &subsiteWatchBatchRepo{
		gwSubsiteRepoStub: gwSubsiteRepoStub{
			advSubsiteRepo: advSubsiteRepo{subsites: map[int64]*Subsite{10: subA}},
		},
	}
	// Wrap with a minimal in-memory attachment repo
	attRepo := &memSubsiteTicketAttachmentRepo{subsiteWatchBatchRepo: repo}
	subSvc := NewSubsiteService(attRepo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// 1) Valid PNG succeeds
	att, err := consoleSvc.UploadOwnerTicketAttachment(ctx, subA, ticket.UploadTicketAttachmentInput{
		FileName: "../../evil<script>.png",
		Data:     makeTestPNGBytes(t, 12, 8),
	})
	require.NoError(t, err)
	require.NotNil(t, att)
	require.Equal(t, "image/png", att.ContentType)
	require.Equal(t, 12, att.Width)
	require.Equal(t, 8, att.Height)
	require.NotContains(t, att.FileName, "..")
	require.NotContains(t, att.FileName, "<")

	// 2) SVG payload rejected
	_, err = consoleSvc.UploadOwnerTicketAttachment(ctx, subA, ticket.UploadTicketAttachmentInput{
		FileName: "xss.svg",
		Data:     []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`),
	})
	require.ErrorIs(t, err, ticket.ErrTicketAttachmentUnsupported)

	// 3) Truncated GIF89a + HTML polyglot rejected by full image.Decode
	_, err = consoleSvc.UploadOwnerTicketAttachment(ctx, subA, ticket.UploadTicketAttachmentInput{
		FileName: "polyglot.gif",
		Data:     []byte("GIF89a<html><script>alert(1)</script></html>"),
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, ticket.ErrTicketAttachmentUnsupported) || errors.Is(err, ticket.ErrTicketAttachmentInvalid))

	// 4) Plain text rejected
	_, err = consoleSvc.UploadOwnerTicketAttachment(ctx, subA, ticket.UploadTicketAttachmentInput{
		FileName: "note.txt",
		Data:     []byte("not an image"),
	})
	require.ErrorIs(t, err, ticket.ErrTicketAttachmentUnsupported)

	// 5) Oversized (>5MB) rejected
	_, err = consoleSvc.UploadOwnerTicketAttachment(ctx, subA, ticket.UploadTicketAttachmentInput{
		FileName: "huge.png",
		Data:     make([]byte, ticket.TicketMaxAttachmentBytes+1),
	})
	require.ErrorIs(t, err, ticket.ErrTicketAttachmentTooLarge)

	// 6) Duplicate / >4 attachment IDs rejected on create & reply
	_, err = consoleSvc.ReplyOwnerTicketWithAttachments(ctx, subA, 1, "", []int64{att.ID, att.ID})
	require.ErrorIs(t, err, ticket.ErrTicketAttachmentInvalid)
	_, err = consoleSvc.CreateOwnerTicketWithAttachments(ctx, subA, "sub", "", "normal", []int64{1, 2, 3, 4, 5})
	require.Error(t, err)
}

type memSubsiteTicketAttachmentRepo struct {
	*subsiteWatchBatchRepo
	nextID int64
}

func (r *memSubsiteTicketAttachmentRepo) UploadSubsiteTicketAttachment(_ context.Context, _, _ int64, record ticket.TicketAttachmentRecord) (*ticket.TicketAttachment, error) {
	r.nextID++
	return &ticket.TicketAttachment{
		ID:          r.nextID,
		FileName:    record.FileName,
		ContentType: record.ContentType,
		SizeBytes:   record.SizeBytes,
		Width:       record.Width,
		Height:      record.Height,
		CreatedAt:   time.Now().UTC(),
	}, nil
}

func (r *memSubsiteTicketAttachmentRepo) GetSubsiteTicketAttachment(_ context.Context, _, _, _, _ int64) (*ticket.TicketAttachmentContent, error) {
	return nil, ticket.ErrTicketAttachmentNotFound
}

func (r *memSubsiteTicketAttachmentRepo) DeletePendingSubsiteTicketAttachment(_ context.Context, _, _, _ int64) error {
	return nil
}

func (r *memSubsiteTicketAttachmentRepo) CreateSubsiteOwnerTicketWithAttachments(_ context.Context, _, _ int64, _, _, _ string, _ []int64, _ bool) (*SubsiteTicketDetail, error) {
	return &SubsiteTicketDetail{}, nil
}

func (r *memSubsiteTicketAttachmentRepo) ReplySubsiteTicketWithAttachments(_ context.Context, _, _, _ int64, _ string, _ []int64, _ bool) (*SubsiteTicketMessageItem, error) {
	return &SubsiteTicketMessageItem{}, nil
}
