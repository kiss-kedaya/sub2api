package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

type countingPenaltyConnector struct {
	calls *atomic.Int64
}

func (c countingPenaltyConnector) Connect(context.Context) (driver.Conn, error) {
	c.calls.Add(1)
	return nil, errors.New("unexpected security penalty database call")
}

func (c countingPenaltyConnector) Driver() driver.Driver { return nil }

func countingPenaltyTestService(t *testing.T, cfg SecurityPenaltyConfig) (*SecurityPenaltyService, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	db := sql.OpenDB(countingPenaltyConnector{calls: &calls})
	t.Cleanup(func() { _ = db.Close() })
	return &SecurityPenaltyService{db: db, cached: cfg, expires: time.Now().Add(time.Hour)}, &calls
}

func startModerationSMTPDialCounter(t *testing.T) (*atomic.Int64, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var dials atomic.Int64
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			dials.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return &dials, tcpAddr.Port
}

func TestContentModerationCheck_ObserveKeywordOnlyHitLogsWithoutBlockingBanningOrCallingAPI(t *testing.T) {
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{Results: []moderationAPIResult{{
			CategoryScores: map[string]float64{"sexual": 0.99},
		}}})
	}))
	defer server.Close()

	smtpDials, port := startModerationSMTPDialCounter(t)
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModeObserve
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.BlockedKeywords = []string{"secret-token"}
	cfg.BaseURL = server.URL
	cfg.APIKeys = []string{} // keyword_only must work with zero API keys configured
	cfg.PreHashCheckEnabled = true
	cfg.AutoBanEnabled = true
	cfg.BanThreshold = 1
	cfg.EmailOnHit = true
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: string(rawCfg),
		SettingKeySMTPHost:                "127.0.0.1",
		SettingKeySMTPPort:                strconv.Itoa(port),
		SettingKeySMTPUsername:            "u",
		SettingKeySMTPPassword:            "test-password",
		SettingKeySMTPFrom:                "noreply@example.com",
	}}
	emailSvc := NewEmailService(settingRepo, nil)
	repo := &contentModerationTestRepo{}
	hashCache := &contentModerationTestHashCache{}
	userID := int64(8001)
	userRepo := &autobanTestUserRepo{contentModerationTestUserRepo: contentModerationTestUserRepo{
		user: &User{ID: userID, Email: "user@example.com", Role: RoleUser, Status: StatusActive},
	}}
	invalidator := &contentModerationTestAuthCacheInvalidator{}
	notifier := newAutobanNotifyRecorder()

	penaltyCfg := penaltyTestConfig()
	penalties, penaltyCalls := countingPenaltyTestService(t, penaltyCfg)

	svc := NewContentModerationService(settingRepo, repo, hashCache, nil, userRepo, nil, invalidator, emailSvc)
	svc.SetSecurityPenalties(penalties)
	svc.SetAdminBanNotifier(notifier.notify)

	decision, err := svc.Check(context.Background(), ContentModerationCheckInput{
		RequestID: "req-kw-obs-1",
		UserID:    userID,
		UserEmail: "user@example.com",
		Endpoint:  "/v1/messages",
		Provider:  "anthropic",
		Protocol:  ContentModerationProtocolAnthropicMessages,
		Body:      []byte(`{"messages":[{"role":"user","content":"please check SECRET-TOKEN quietly"}]}`),
	})

	require.NoError(t, err)
	require.True(t, decision.Allowed, "observe mode must never block on keyword hit")
	require.False(t, decision.Blocked)
	require.True(t, decision.Flagged)
	require.Equal(t, ContentModerationActionAllow, decision.Action)
	require.Equal(t, contentModerationKeywordCategory, decision.HighestCategory)
	require.Zero(t, upstreamCalls.Load(), "keyword_only in observe mode must never call upstream moderation API")

	logs := requireContentModerationLogCount(t, repo, 1)
	require.Equal(t, ContentModerationModeObserve, logs[0].Mode)
	require.Equal(t, ContentModerationActionAllow, logs[0].Action)
	require.True(t, logs[0].Flagged)
	require.Equal(t, contentModerationKeywordCategory, logs[0].HighestCategory)
	require.Equal(t, "secret-token", logs[0].MatchedKeyword)
	require.Zero(t, logs[0].ViolationCount, "observe hit must not increment violation count")
	require.False(t, logs[0].AutoBanned, "observe hit must never auto-ban")
	require.False(t, logs[0].EmailSent, "observe hit must not send user email")

	require.Empty(t, hashCache.snapshotRecorded(), "keyword observe hit must not pollute Redis hash cache")
	require.Empty(t, userRepo.updated, "user status must remain active")
	require.Equal(t, StatusActive, userRepo.user.Status)
	require.Empty(t, invalidator.userIDs)
	require.Zero(t, smtpDials.Load(), "observe hit must not dial SMTP")
	require.Empty(t, notifier.snapshot())
	require.Zero(t, penaltyCalls.Load(), "observe hit must not attempt to record a security penalty strike")
}

func TestContentModerationCheck_ObserveKeywordOnlyMissSkipsHashBlockAndAPI(t *testing.T) {
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{Results: []moderationAPIResult{{
			CategoryScores: map[string]float64{"sexual": 0.99},
		}}})
	}))
	defer server.Close()

	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModeObserve
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.BlockedKeywords = []string{"never-matches"}
	cfg.BaseURL = server.URL
	cfg.APIKeys = []string{"test-key"}
	cfg.PreHashCheckEnabled = true
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	content := ContentModerationInput{Text: "clean prompt previously hashed"}
	content.Normalize()
	hashCache := &contentModerationTestHashCache{hashes: map[string]struct{}{
		content.Hash(): {},
	}}
	repo := &contentModerationTestRepo{}
	svc := NewContentModerationService(
		&contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: string(rawCfg),
		}},
		repo,
		hashCache,
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	decision, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   8002,
		Endpoint: "/v1/chat/completions",
		Provider: "openai",
		Protocol: ContentModerationProtocolOpenAIChat,
		Body:     []byte(`{"messages":[{"role":"user","content":"clean prompt previously hashed"}]}`),
	})

	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.False(t, decision.Blocked)
	require.Equal(t, ContentModerationActionAllow, decision.Action)
	require.Empty(t, hashCache.snapshotChecked(), "observe + keyword_only must not check pre-hash block cache")
	time.Sleep(50 * time.Millisecond)
	require.Zero(t, upstreamCalls.Load(), "observe + keyword_only must never call upstream moderation API")
	require.Empty(t, repo.snapshotLogs())
}

func TestContentModerationCheck_ObserveNeverBlocksOnPreHashAndNeverAutoBansOnAPIHit(t *testing.T) {
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{Results: []moderationAPIResult{{
			CategoryScores: map[string]float64{"sexual": 0.99},
		}}})
	}))
	defer server.Close()

	smtpDials, port := startModerationSMTPDialCounter(t)
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModeObserve
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordAndAPI
	cfg.BlockedKeywords = []string{"other-keyword"}
	cfg.BaseURL = server.URL
	cfg.APIKeys = []string{"test-key"}
	cfg.PreHashCheckEnabled = true
	cfg.AutoBanEnabled = true
	cfg.BanThreshold = 1
	cfg.EmailOnHit = true
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	content := ContentModerationInput{Text: "previously flagged text"}
	content.Normalize()
	hashCache := &contentModerationTestHashCache{hashes: map[string]struct{}{
		content.Hash(): {},
	}}
	settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: string(rawCfg),
		SettingKeySMTPHost:                "127.0.0.1",
		SettingKeySMTPPort:                strconv.Itoa(port),
		SettingKeySMTPUsername:            "u",
		SettingKeySMTPPassword:            "test-password",
		SettingKeySMTPFrom:                "noreply@example.com",
	}}
	emailSvc := NewEmailService(settingRepo, nil)
	repo := &contentModerationTestRepo{}
	userID := int64(8003)
	userRepo := &autobanTestUserRepo{contentModerationTestUserRepo: contentModerationTestUserRepo{
		user: &User{ID: userID, Email: "observe@example.com", Role: RoleUser, Status: StatusActive},
	}}
	invalidator := &contentModerationTestAuthCacheInvalidator{}
	penalties, penaltyCalls := countingPenaltyTestService(t, penaltyTestConfig())

	svc := NewContentModerationService(settingRepo, repo, hashCache, nil, userRepo, nil, invalidator, emailSvc)
	svc.SetSecurityPenalties(penalties)

	decision, err := svc.Check(context.Background(), ContentModerationCheckInput{
		RequestID: "req-api-obs-1",
		UserID:    userID,
		UserEmail: "observe@example.com",
		Endpoint:  "/v1/chat/completions",
		Provider:  "openai",
		Protocol:  ContentModerationProtocolOpenAIChat,
		Body:      []byte(`{"messages":[{"role":"user","content":"previously flagged text"}]}`),
	})

	require.NoError(t, err)
	require.True(t, decision.Allowed, "observe mode must never block even when PreHashCheckEnabled=true and hash is cached")
	require.False(t, decision.Blocked)
	require.Equal(t, ContentModerationActionAllow, decision.Action)
	require.Empty(t, hashCache.snapshotChecked(), "observe mode must skip pre-hash blocking lookup")

	logs := requireContentModerationLogCount(t, repo, 1)
	require.Equal(t, int32(1), upstreamCalls.Load())
	require.Equal(t, ContentModerationModeObserve, logs[0].Mode)
	require.Equal(t, ContentModerationActionAllow, logs[0].Action)
	require.True(t, logs[0].Flagged)
	require.Equal(t, "sexual", logs[0].HighestCategory)
	require.Zero(t, logs[0].ViolationCount, "observe API hit must not increment violation count")
	require.False(t, logs[0].AutoBanned, "observe API hit must never auto-ban")
	require.False(t, logs[0].EmailSent, "observe API hit must not send user email")

	require.Empty(t, userRepo.updated)
	require.Equal(t, StatusActive, userRepo.user.Status)
	require.Empty(t, invalidator.userIDs)
	require.Zero(t, smtpDials.Load())
	require.Zero(t, penaltyCalls.Load(), "observe API hit must not attempt to record a security penalty strike")
}

func TestContentModerationCheck_ObserveKeywordAndAPIShortCircuitsOnKeywordHit(t *testing.T) {
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{Results: []moderationAPIResult{{
			CategoryScores: map[string]float64{"sexual": 0.99},
		}}})
	}))
	defer server.Close()

	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModeObserve
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordAndAPI
	cfg.BlockedKeywords = []string{"alpha-trigger"}
	cfg.BaseURL = server.URL
	cfg.APIKeys = []string{"test-key"}
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	repo := &contentModerationTestRepo{}
	svc := NewContentModerationService(
		&contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: string(rawCfg),
		}},
		repo,
		&contentModerationTestHashCache{},
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	decision, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   8004,
		Endpoint: "/v1/chat/completions",
		Provider: "openai",
		Protocol: ContentModerationProtocolOpenAIChat,
		Body:     []byte(`{"messages":[{"role":"user","content":"contains ALPHA-TRIGGER word"}]}`),
	})

	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.False(t, decision.Blocked)
	require.True(t, decision.Flagged)
	logs := requireContentModerationLogCount(t, repo, 1)
	require.Equal(t, "alpha-trigger", logs[0].MatchedKeyword)
	require.Equal(t, ContentModerationModeObserve, logs[0].Mode)
	require.Equal(t, ContentModerationActionAllow, logs[0].Action)
	time.Sleep(50 * time.Millisecond)
	require.Zero(t, upstreamCalls.Load(), "keyword_and_api in observe mode must short-circuit upstream API on keyword hit")
}

func TestContentModerationCheck_ObserveAPIOnlyIgnoresKeywords(t *testing.T) {
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{Results: []moderationAPIResult{{
			CategoryScores: map[string]float64{"sexual": 0.05},
		}}})
	}))
	defer server.Close()

	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModeObserve
	cfg.KeywordBlockingMode = ContentModerationKeywordModeAPIOnly
	cfg.BlockedKeywords = []string{"secret-token"}
	cfg.BaseURL = server.URL
	cfg.APIKeys = []string{"test-key"}
	cfg.RecordNonHits = true
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	repo := &contentModerationTestRepo{}
	svc := NewContentModerationService(
		&contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: string(rawCfg),
		}},
		repo,
		&contentModerationTestHashCache{},
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	decision, err := svc.Check(context.Background(), ContentModerationCheckInput{
		UserID:   8005,
		Endpoint: "/v1/chat/completions",
		Provider: "openai",
		Protocol: ContentModerationProtocolOpenAIChat,
		Body:     []byte(`{"messages":[{"role":"user","content":"contains secret-token"}]}`),
	})

	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.False(t, decision.Flagged)
	logs := requireContentModerationLogCount(t, repo, 1)
	require.Equal(t, int32(1), upstreamCalls.Load())
	require.False(t, logs[0].Flagged)
	require.Empty(t, logs[0].MatchedKeyword)
}

func TestContentModeration_ObserveLogsExcludedFromFuturePreBlockBanCount(t *testing.T) {
	userID := int64(8006)
	repo := &contentModerationTestRepo{}
	// Seed 20 observe-mode flagged logs in the rolling window.
	for i := 0; i < 20; i++ {
		id := userID
		repo.logs = append(repo.logs, ContentModerationLog{
			UserID:          &id,
			Mode:            ContentModerationModeObserve,
			Action:          ContentModerationActionAllow,
			Flagged:         true,
			HighestCategory: contentModerationKeywordCategory,
			MatchedKeyword:  "secret-token",
			CreatedAt:       time.Now().Add(-time.Minute),
		})
	}
	userRepo := &autobanTestUserRepo{contentModerationTestUserRepo: contentModerationTestUserRepo{
		user: &User{ID: userID, Email: "u@example.com", Role: RoleUser, Status: StatusActive},
	}}
	svc := NewContentModerationService(nil, repo, nil, nil, userRepo, nil, nil, nil)

	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.AutoBanEnabled = true
	cfg.BanThreshold = 5
	cfg.ViolationWindowHours = 720

	preBlockLog := &ContentModerationLog{
		UserID:          &userID,
		Mode:            ContentModerationModePreBlock,
		Action:          ContentModerationActionKeywordBlock,
		Flagged:         true,
		HighestCategory: contentModerationKeywordCategory,
		MatchedKeyword:  "secret-token",
		CreatedAt:       time.Now(),
	}
	banned := svc.applyFlaggedAccountSideEffects(context.Background(), cfg, preBlockLog)
	require.False(t, banned, "historical observe logs must never accumulate toward a pre_block ban threshold")
	require.Equal(t, 1, preBlockLog.ViolationCount)
	require.Empty(t, userRepo.updated)
}

func TestContentModeration_AsyncObserveTaskNeverBansEvenAfterModeSwitchesToPreBlock(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{Results: []moderationAPIResult{{
			CategoryScores: map[string]float64{"sexual": 0.99},
		}}})
	}))
	defer server.Close()

	userID := int64(8007)
	repo := &contentModerationTestRepo{}
	userRepo := &autobanTestUserRepo{contentModerationTestUserRepo: contentModerationTestUserRepo{
		user: &User{ID: userID, Email: "race@example.com", Role: RoleUser, Status: StatusActive},
	}}
	svc := NewContentModerationService(nil, repo, &contentModerationTestHashCache{}, nil, userRepo, nil, nil, nil)

	// Simulate worker invoking checkSync(..., allowBlock=false) after config switched to pre_block.
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.BaseURL = server.URL
	cfg.APIKeys = []string{"test-key"}
	cfg.AutoBanEnabled = true
	cfg.BanThreshold = 1

	decision := svc.checkSync(context.Background(), ContentModerationCheckInput{
		RequestID: "req-race-1",
		UserID:    userID,
		UserEmail: "race@example.com",
		Protocol:  ContentModerationProtocolOpenAIChat,
		Body:      []byte(`{"messages":[{"role":"user","content":"flagged"}]}`),
	}, cfg, ContentModerationInput{Text: "flagged"}, "hash", contentModerationIntPtr(12), false)

	require.True(t, decision.Allowed)
	require.False(t, decision.Blocked)
	logs := repo.snapshotLogs()
	require.Len(t, logs, 1)
	require.Equal(t, ContentModerationModeObserve, logs[0].Mode, "async observe task must stamp observe mode even if config changed mid-flight")
	require.Zero(t, logs[0].ViolationCount)
	require.False(t, logs[0].AutoBanned)
	require.Empty(t, userRepo.updated)
}

func TestContentModeration_HashBlockNeverTriggersSecurityPenalty(t *testing.T) {
	penalties, penaltyCalls := countingPenaltyTestService(t, penaltyTestConfig())
	repo := &contentModerationTestRepo{}
	svc := NewContentModerationService(nil, repo, nil, nil, nil, nil, nil, nil)
	svc.SetSecurityPenalties(penalties)

	uid := int64(8008)
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	log := &ContentModerationLog{
		UserID:    &uid,
		RequestID: "req-hash-block-1",
		Mode:      ContentModerationModePreBlock,
		Action:    ContentModerationActionHashBlock,
		Flagged:   true,
	}

	svc.persistContentModerationLog(context.Background(), cfg, log, "hash", false, false)
	// Also test direct call defense-in-depth
	svc.recordSecurityPenaltyFromModeration(context.Background(), log)
	require.Zero(t, penaltyCalls.Load(), "hash_block must never attempt to record a security penalty")
	require.Len(t, repo.snapshotLogs(), 1)
}

func TestContentModeration_GetStatusIncludesKeywordBlockingMode(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModeObserve
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	svc := &ContentModerationService{
		settingRepo: &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: string(rawCfg),
		}},
		keyHealth: make(map[string]*contentModerationKeyHealth),
	}

	status, err := svc.GetStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, ContentModerationModeObserve, status.Mode)
	require.Equal(t, ContentModerationKeywordModeKeywordOnly, status.KeywordBlockingMode)
}

func TestContentModeration_SideEffectGuardsRejectObserveAndOffModes(t *testing.T) {
	userID := int64(8009)
	for _, tc := range []struct {
		name    string
		cfgMode string
		logMode string
	}{
		{name: "cfg observe", cfgMode: ContentModerationModeObserve, logMode: ContentModerationModePreBlock},
		{name: "cfg off", cfgMode: ContentModerationModeOff, logMode: ContentModerationModePreBlock},
		{name: "log observe", cfgMode: ContentModerationModePreBlock, logMode: ContentModerationModeObserve},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &contentModerationTestRepo{}
			seedFlaggedLogs(repo, userID, 15)
			userRepo := &autobanTestUserRepo{contentModerationTestUserRepo: contentModerationTestUserRepo{
				user: &User{ID: userID, Email: "u@example.com", Role: RoleUser, Status: StatusActive},
			}}
			svc := NewContentModerationService(nil, repo, nil, nil, userRepo, nil, nil, nil)
			cfg := defaultContentModerationConfig()
			cfg.Enabled = true
			cfg.Mode = tc.cfgMode
			cfg.AutoBanEnabled = true
			cfg.BanThreshold = 1

			log := &ContentModerationLog{
				UserID:    &userID,
				UserEmail: "u@example.com",
				Mode:      tc.logMode,
				Action:    ContentModerationActionAllow,
				Flagged:   true,
			}
			require.False(t, svc.applyFlaggedAccountSideEffects(context.Background(), cfg, log))
			require.Zero(t, log.ViolationCount)
			require.False(t, log.AutoBanned)
			require.Empty(t, userRepo.updated)
		})
	}
}

func TestContentModeration_PreBlockKeywordHitRecordsSecurityPenalty(t *testing.T) {
	penalties, penaltyMock := penaltyTestService(t, penaltyTestConfig())
	repo := &contentModerationTestRepo{}
	svc := NewContentModerationService(nil, repo, nil, nil, nil, nil, nil, nil)
	svc.SetSecurityPenalties(penalties)

	uid := int64(8010)
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.AutoBanEnabled = false
	log := &ContentModerationLog{
		UserID:         &uid,
		RequestID:      "req-preblock-kw-1",
		Mode:           ContentModerationModePreBlock,
		Action:         ContentModerationActionKeywordBlock,
		Flagged:        true,
		MatchedKeyword: "badword",
	}

	penaltyMock.ExpectBegin()
	penaltyMock.ExpectQuery("SELECT session_key FROM security_penalty_request_context").WithArgs(uid, "req-preblock-kw-1").WillReturnError(sqlmock.ErrCancelled)
	penaltyMock.ExpectRollback()

	svc.persistContentModerationLog(context.Background(), cfg, log, "hash", false, true)
	require.NoError(t, penaltyMock.ExpectationsWereMet(), "pre_block keyword_block must still feed into security penalties")
}
