//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type fakeGitHubAPIServer struct {
	mu                 sync.Mutex
	privateRepo        bool
	canPush            bool
	expectedToken      string
	releasesByTag      map[string]*githubRelease
	assetsByID         map[int64][]byte
	assetMetaByID      map[int64]githubReleaseAsset
	nextReleaseID      int64
	nextAssetID        int64
	deletedAssetIDs    []int64
	cdnServer          *httptest.Server
	cdnSawAuthHeader   bool
	server             *httptest.Server
	overrideUploadHost string
}

func newFakeGitHubAPIServer(t *testing.T, expectedToken string) *fakeGitHubAPIServer {
	t.Helper()
	fake := &fakeGitHubAPIServer{
		privateRepo:   true,
		canPush:       true,
		expectedToken: expectedToken,
		releasesByTag: make(map[string]*githubRelease),
		assetsByID:    make(map[int64][]byte),
		assetMetaByID: make(map[int64]githubReleaseAsset),
		nextReleaseID: 100,
		nextAssetID:   5000,
	}

	fake.cdnServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		if r.Header.Get("Authorization") != "" {
			fake.cdnSawAuthHeader = true
		}
		var body []byte
		if strings.HasPrefix(r.URL.Path, "/download/") {
			rawID := strings.TrimPrefix(r.URL.Path, "/download/")
			for id, data := range fake.assetsByID {
				if rawID == formatInt64(id) {
					body = append([]byte(nil), data...)
					break
				}
			}
		}
		fake.mu.Unlock()
		if body == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(body)
	}))
	t.Cleanup(fake.cdnServer.Close)

	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fake.expectedToken {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Bad credentials"})
			return
		}
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/repos/acme/backups":
			fake.mu.Lock()
			priv, push := fake.privateRepo, fake.canPush
			fake.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"full_name":      "acme/backups",
				"private":        priv,
				"default_branch": "main",
				"permissions": map[string]bool{
					"push": push,
				},
			})
		case r.Method == http.MethodGet && path == "/repos/acme/backups/releases":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/repos/acme/backups/releases/tags/"):
			tag := strings.TrimPrefix(path, "/repos/acme/backups/releases/tags/")
			fake.mu.Lock()
			rel, ok := fake.releasesByTag[tag]
			fake.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Not Found"})
				return
			}
			_ = json.NewEncoder(w).Encode(rel)
		case r.Method == http.MethodPost && path == "/repos/acme/backups/releases":
			var req struct {
				TagName string `json:"tag_name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			fake.mu.Lock()
			fake.nextReleaseID++
			uploadHost := fake.server.URL
			if fake.overrideUploadHost != "" {
				uploadHost = fake.overrideUploadHost
			}
			rel := &githubRelease{
				ID:        fake.nextReleaseID,
				TagName:   req.TagName,
				UploadURL: uploadHost + "/uploads/repos/acme/backups/releases/" + formatInt64(fake.nextReleaseID) + "/assets{?name,label}",
				Assets:    []githubReleaseAsset{},
			}
			fake.releasesByTag[req.TagName] = rel
			fake.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(rel)
		case r.Method == http.MethodPost && strings.HasPrefix(path, "/uploads/repos/acme/backups/releases/") && strings.HasSuffix(path, "/assets"):
			name := r.URL.Query().Get("name")
			data, _ := io.ReadAll(r.Body)
			fake.mu.Lock()
			fake.nextAssetID++
			assetID := fake.nextAssetID
			asset := githubReleaseAsset{
				ID:          assetID,
				Name:        name,
				Size:        int64(len(data)),
				ContentType: r.Header.Get("Content-Type"),
			}
			fake.assetsByID[assetID] = data
			fake.assetMetaByID[assetID] = asset
			for _, rel := range fake.releasesByTag {
				if strings.Contains(path, "/releases/"+formatInt64(rel.ID)+"/assets") {
					rel.Assets = append(rel.Assets, asset)
					break
				}
			}
			fake.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(asset)
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/repos/acme/backups/releases/assets/"):
			rawID := strings.TrimPrefix(path, "/repos/acme/backups/releases/assets/")
			w.Header().Set("Location", fake.cdnServer.URL+"/download/"+rawID+"?sig=signed-temp-token")
			w.WriteHeader(http.StatusFound)
		case r.Method == http.MethodDelete && strings.HasPrefix(path, "/repos/acme/backups/releases/assets/"):
			rawID := strings.TrimPrefix(path, "/repos/acme/backups/releases/assets/")
			fake.mu.Lock()
			for id := range fake.assetsByID {
				if formatInt64(id) == rawID {
					delete(fake.assetsByID, id)
					delete(fake.assetMetaByID, id)
					fake.deletedAssetIDs = append(fake.deletedAssetIDs, id)
					break
				}
			}
			fake.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func formatInt64(v int64) string {
	return json.Number(bytes.NewBufferString(string(mustFormatInt(v))).String()).String()
}

func mustFormatInt(v int64) []byte {
	b, _ := json.Marshal(v)
	return b
}

func allowPrivateAdminOutboundForTest(t *testing.T) {
	t.Helper()
	prev := adminOutboundAllowPrivateForTest.Swap(true)
	t.Cleanup(func() {
		adminOutboundAllowPrivateForTest.Store(prev)
	})
}

func generateTestAgeRecipient(t *testing.T) (*age.X25519Identity, string) {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	require.NoError(t, err)
	return id, id.Recipient().String()
}

func TestBackupService_GitHubReleases_PrivateRepoEnforcementAndCredentialOriginBinding(t *testing.T) {
	allowPrivateAdminOutboundForTest(t)
	ctx := context.Background()
	fake := newFakeGitHubAPIServer(t, "test-pat-value")

	repo := newMockSettingRepo()
	cfg := &config.Config{
		Database: config.DatabaseConfig{DBName: "sub2api"},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
	}
	svc := NewBackupService(repo, cfg, &plainEncryptor{}, nil, &mockDumper{})

	// 1. Save valid GitHub config; GET masks token and sets token_configured=true.
	saved, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "https://github.com/acme/backups.git",
		Token:      "test-pat-value",
		TagPrefix:  "kedaya-critical",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)
	require.Equal(t, "acme/backups", saved.Repository)
	require.Equal(t, "kedaya-critical", saved.TagPrefix)
	require.Empty(t, saved.Token)
	require.True(t, saved.TokenConfigured)

	// 2. TestConnection succeeds using stored token on private repo.
	require.NoError(t, svc.TestGitHubConnection(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		APIBaseURL: fake.server.URL,
	}))

	// 3. Public repo is strictly rejected.
	fake.mu.Lock()
	fake.privateRepo = false
	fake.mu.Unlock()
	err = svc.TestGitHubConnection(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		APIBaseURL: fake.server.URL,
	})
	require.ErrorIs(t, err, ErrBackupGitHubRepoNotPrivate)
	fake.mu.Lock()
	fake.privateRepo = true
	fake.mu.Unlock()

	// 4. Read-only token (push=false) is rejected.
	fake.mu.Lock()
	fake.canPush = false
	fake.mu.Unlock()
	err = svc.TestGitHubConnection(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		APIBaseURL: fake.server.URL,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "write")
	fake.mu.Lock()
	fake.canPush = true
	fake.mu.Unlock()

	// 5. Credential-origin binding: changing APIBaseURL origin without a new token MUST NOT reuse stored token.
	otherHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request leaked to different origin: %s", r.URL.String())
		w.WriteHeader(http.StatusTeapot)
	}))
	defer otherHost.Close()

	err = svc.TestGitHubConnection(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		APIBaseURL: otherHost.URL,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "token")

	updatedOther, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		TagPrefix:  "kedaya-critical",
		APIBaseURL: otherHost.URL,
	})
	require.NoError(t, err)
	require.False(t, updatedOther.TokenConfigured, "changing API origin must clear inherited token")
}

type scopedMockDumper struct {
	mockDumper
}

func (d *scopedMockDumper) DumpWithOptions(ctx context.Context, _ BackupDumpOptions) (io.ReadCloser, error) {
	return d.Dump(ctx)
}

func TestBackupService_GitHubReleases_RequiresAgeEncryptionAndEndToEndLifecycle(t *testing.T) {
	allowPrivateAdminOutboundForTest(t)
	ctx := context.Background()
	fake := newFakeGitHubAPIServer(t, "test-pat-e2e")
	ageIdentity, agePubKey := generateTestAgeRecipient(t)

	repo := newMockSettingRepo()
	cfg := &config.Config{
		Database: config.DatabaseConfig{DBName: "sub2api"},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
	}
	svc := NewBackupService(repo, cfg, &plainEncryptor{}, nil, &scopedMockDumper{mockDumper: mockDumper{dumpData: []byte("-- critical sql dump payload")}})
	svc.cronSched = cron.New()

	_, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-e2e",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)

	// Without age recipient, GitHub backup and enabled GitHub schedule are both rejected.
	_, err = svc.CreateBackupWithOptions(ctx, "manual", 0, BackupOptions{
		CriticalOnly:    true,
		StorageProvider: BackupStorageProviderGitHub,
		PreserveRemote:  true,
	})
	require.ErrorIs(t, err, ErrBackupGitHubNeedsRecipient)

	_, err = svc.UpdateSchedule(ctx, BackupScheduleConfig{
		Enabled:         true,
		CronExpr:        "2 * * * *",
		StorageProvider: BackupStorageProviderGitHub,
		DisableCleanup:  true,
		CriticalOnly:    true,
	})
	require.ErrorIs(t, err, ErrBackupGitHubNeedsRecipient)

	// Save schedule with age public key + DisableCleanup=true: RetainDays & RetainCount normalize to 0.
	savedSched, err := svc.UpdateSchedule(ctx, BackupScheduleConfig{
		Enabled:         true,
		CronExpr:        "2 * * * *",
		RetainDays:      7,
		RetainCount:     35,
		DisableCleanup:  true,
		StorageProvider: BackupStorageProviderGitHub,
		CriticalOnly:    true,
		AgeRecipients:   []string{agePubKey},
	})
	require.NoError(t, err)
	require.True(t, savedSched.DisableCleanup)
	require.Equal(t, 0, savedSched.RetainDays)
	require.Equal(t, 0, savedSched.RetainCount)

	// Upload encrypted backup to GitHub Releases.
	record, err := svc.CreateBackupWithOptions(ctx, "manual", 0, BackupOptions{
		CriticalOnly:    true,
		StorageProvider: BackupStorageProviderGitHub,
		PreserveRemote:  true,
	})
	require.NoError(t, err)
	require.Equal(t, "completed", record.Status)
	require.Equal(t, BackupStorageProviderGitHub, record.StorageProvider)
	require.True(t, record.Encrypted)
	require.True(t, record.PreserveRemote)
	require.Empty(t, record.ExpiresAt)
	require.True(t, strings.HasPrefix(record.S3Key, githubAssetKeyPrefix), "locator must carry asset ID: %s", record.S3Key)
	require.Contains(t, record.StorageLocation, "acme/backups@crit-")

	// PresignURL returns the 302 CDN Location URL without exposing PAT.
	dl, err := svc.GetBackupDownloadURL(ctx, record.ID)
	require.NoError(t, err)
	require.Contains(t, dl.URL, fake.cdnServer.URL+"/download/")
	require.NotContains(t, dl.URL, "test-pat-e2e")

	// Direct Download follows cross-origin redirect WITHOUT leaking Authorization header, and payload decrypts cleanly.
	store, err := svc.getStoreForRecord(ctx, record)
	require.NoError(t, err)
	rc, err := store.Download(ctx, record.S3Key)
	require.NoError(t, err)
	ciphertext, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	require.False(t, fake.cdnSawAuthHeader, "Authorization header must be stripped on cross-origin redirect")

	decReader, err := age.Decrypt(bytes.NewReader(ciphertext), ageIdentity)
	require.NoError(t, err)
	plainGzip, err := io.ReadAll(decReader)
	require.NoError(t, err)
	require.NotEmpty(t, plainGzip)

	// DeleteBackup removes the GitHub release asset and record.
	require.NoError(t, svc.DeleteBackup(ctx, record.ID))
	fake.mu.Lock()
	require.Len(t, fake.deletedAssetIDs, 1)
	require.Empty(t, fake.assetsByID)
	fake.mu.Unlock()
}

func TestBackupService_GitHubReleases_MonthlyRolloverWhenReleaseFull(t *testing.T) {
	allowPrivateAdminOutboundForTest(t)
	ctx := context.Background()
	fake := newFakeGitHubAPIServer(t, "test-pat-roll")
	_, agePubKey := generateTestAgeRecipient(t)

	// Pre-fill current month release with 950 assets so upload rolls over to -p2.
	baseTag := "crit-" + time.Now().Format("2006-01")
	fullAssets := make([]githubReleaseAsset, githubMaxAssetsPerRelease)
	for i := range fullAssets {
		fullAssets[i] = githubReleaseAsset{ID: int64(i + 1), Name: "old.age"}
	}
	fake.releasesByTag[baseTag] = &githubRelease{
		ID:        99,
		TagName:   baseTag,
		UploadURL: fake.server.URL + "/uploads/repos/acme/backups/releases/99/assets{?name,label}",
		Assets:    fullAssets,
	}

	repo := newMockSettingRepo()
	cfg := &config.Config{
		Database: config.DatabaseConfig{DBName: "sub2api"},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
		Backup:   config.BackupConfig{AgeRecipients: []string{agePubKey}},
	}
	svc := NewBackupService(repo, cfg, &plainEncryptor{}, nil, &mockDumper{dumpData: []byte("-- payload")})
	_, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-roll",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)

	record, err := svc.CreateBackupWithOptions(ctx, "manual", 0, BackupOptions{
		StorageProvider: BackupStorageProviderGitHub,
	})
	require.NoError(t, err)
	require.Equal(t, "acme/backups@"+baseTag+"-p2", record.StorageLocation)
}

func TestBackupService_PreserveRemote_NeverDeletesRemoteAssetOnTrimOrCleanup(t *testing.T) {
	allowPrivateAdminOutboundForTest(t)
	ctx := context.Background()
	fake := newFakeGitHubAPIServer(t, "test-pat-keep")

	repo := newMockSettingRepo()
	cfg := &config.Config{
		Database: config.DatabaseConfig{DBName: "sub2api"},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
	}
	svc := NewBackupService(repo, cfg, &plainEncryptor{}, nil, &mockDumper{})
	_, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-keep",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)

	// Seed 100 completed GitHub records with PreserveRemote=true.
	seeded := make([]BackupRecord, 0, maxBackupRecords)
	for i := 0; i < maxBackupRecords; i++ {
		assetID := int64(7000 + i)
		fake.assetsByID[assetID] = []byte("encrypted")
		seeded = append(seeded, BackupRecord{
			ID:              retentionID(i),
			Status:          "completed",
			BackupType:      "postgres",
			FileName:        "crit.sql.gz.age",
			S3Key:           formatGitHubLocatedKey(assetID, "crit-2026-12", "crit.sql.gz.age"),
			StartedAt:       time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Hour).Format(time.RFC3339),
			StorageProvider: BackupStorageProviderGitHub,
			PreserveRemote:  true,
		})
	}
	raw, err := json.Marshal(seeded)
	require.NoError(t, err)
	require.NoError(t, repo.Set(ctx, settingKeyBackupRecords, string(raw)))

	// Adding 101st record trims local list to 100 WITHOUT deleting remote GitHub asset.
	extra := BackupRecord{
		ID:              retentionID(maxBackupRecords),
		Status:          "completed",
		BackupType:      "postgres",
		FileName:        "crit-new.sql.gz.age",
		S3Key:           formatGitHubLocatedKey(8000, "crit-2026-12", "crit-new.sql.gz.age"),
		StartedAt:       time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(maxBackupRecords) * time.Hour).Format(time.RFC3339),
		StorageProvider: BackupStorageProviderGitHub,
		PreserveRemote:  true,
	}
	require.NoError(t, svc.saveRecord(ctx, &extra))

	ids := storedRecordIDs(t, svc)
	require.Len(t, ids, maxBackupRecords)
	require.NotContains(t, ids, retentionID(0))
	require.Contains(t, ids, retentionID(maxBackupRecords))
	fake.mu.Lock()
	require.Empty(t, fake.deletedAssetIDs, "PreserveRemote records must never delete remote GitHub assets on list trim")
	fake.mu.Unlock()

	// cleanupOldBackups also skips PreserveRemote records even if RetainDays/RetainCount are set later.
	require.NoError(t, svc.cleanupOldBackups(ctx, &BackupScheduleConfig{
		RetainDays:  1,
		RetainCount: 1,
	}))
	fake.mu.Lock()
	require.Empty(t, fake.deletedAssetIDs, "PreserveRemote records must survive automatic cleanup")
	fake.mu.Unlock()
}

func TestBackupService_GitHubConfig_ValidationRejectsBadRepoAndSSRF(t *testing.T) {
	prev := adminOutboundAllowPrivateForTest.Swap(false)
	t.Cleanup(func() {
		adminOutboundAllowPrivateForTest.Store(prev)
	})
	ctx := context.Background()
	repo := newMockSettingRepo()
	cfg := &config.Config{
		Database: config.DatabaseConfig{DBName: "sub2api"},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
	}
	svc := NewBackupService(repo, cfg, &plainEncryptor{}, nil, &mockDumper{})

	_, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{Repository: "../etc/passwd"})
	require.Equal(t, 400, infraerrors.Code(err))

	_, err = svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{Repository: "acme/backups", APIBaseURL: "http://127.0.0.1:8080"})
	require.ErrorIs(t, err, ErrAdminOutboundTargetRejected)

	_, err = svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{Repository: "acme/backups", APIBaseURL: "http://api.github.com"})
	require.ErrorIs(t, err, ErrAdminOutboundTargetRejected)

	// Invalid Git tag prefixes (leading dot, trailing dot, .lock suffix) must be rejected.
	for _, badPrefix := range []string{".backup", "backup.", "backup.lock", "bad..prefix"} {
		_, err = svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{Repository: "acme/backups", TagPrefix: badPrefix})
		require.Equal(t, 400, infraerrors.Code(err), "tag prefix %q should be rejected", badPrefix)
	}

	norm, err := NormalizeBackupStorageProvider(" GitHub ")
	require.NoError(t, err)
	require.Equal(t, BackupStorageProviderGitHub, norm)
}

type failingDecryptEncryptor struct {
	failDecrypt bool
}

func (e *failingDecryptEncryptor) Encrypt(plaintext string) (string, error) {
	return "enc:" + plaintext, nil
}

func (e *failingDecryptEncryptor) Decrypt(ciphertext string) (string, error) {
	if e.failDecrypt {
		return "", errors.New("gcm: message authentication failed")
	}
	return strings.TrimPrefix(ciphertext, "enc:"), nil
}

func TestBackupService_GitHub_CorruptTokenFailsClosedAndAllowsReplacementRecovery(t *testing.T) {
	allowPrivateAdminOutboundForTest(t)
	ctx := context.Background()
	fake := newFakeGitHubAPIServer(t, "test-pat-new")

	repo := newMockSettingRepo()
	cfg := &config.Config{
		Database: config.DatabaseConfig{DBName: "sub2api"},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
	}
	enc := &failingDecryptEncryptor{failDecrypt: false}
	svc := NewBackupService(repo, cfg, enc, nil, &mockDumper{})

	_, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-old",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)

	// Simulate encryption key loss/corruption on stored PAT.
	enc.failDecrypt = true

	// GetGitHubConfig stays non-crashing for the UI, but must NOT claim TokenConfigured=true.
	got, err := svc.GetGitHubConfig(ctx)
	require.NoError(t, err)
	require.False(t, got.TokenConfigured)

	// Same-origin save without a replacement token must fail closed instead of re-encrypting ciphertext.
	_, err = svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		TagPrefix:  "crit-v2",
		APIBaseURL: fake.server.URL,
	})
	require.ErrorIs(t, err, ErrBackupGitHubTokenCorrupt)

	// TestGitHubConnection without replacement token also fails closed.
	err = svc.TestGitHubConnection(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		APIBaseURL: fake.server.URL,
	})
	require.ErrorIs(t, err, ErrBackupGitHubTokenCorrupt)

	// Recovery with an explicit replacement token succeeds once encryption is healthy again.
	enc.failDecrypt = false
	updated, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-new",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)
	require.True(t, updated.TokenConfigured)
	require.NoError(t, svc.TestGitHubConnection(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		APIBaseURL: fake.server.URL,
	}))
}

func TestBackupService_GitHub_DeleteSafetyDestinationBindingAndCacheRefresh(t *testing.T) {
	allowPrivateAdminOutboundForTest(t)
	ctx := context.Background()
	_, recipient := generateTestAgeRecipient(t)
	fake := newFakeGitHubAPIServer(t, "test-pat-v1")

	repo := newMockSettingRepo()
	cfg := &config.Config{
		Database: config.DatabaseConfig{DBName: "sub2api"},
		Backup:   config.BackupConfig{AgeRecipients: []string{recipient}},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
	}
	svc := NewBackupService(repo, cfg, &plainEncryptor{}, nil, &mockDumper{dumpData: []byte("-- backup data")})

	_, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-v1",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)

	rec, err := svc.CreateBackupWithOptions(ctx, "manual", 0, BackupOptions{
		StorageProvider: BackupStorageProviderGitHub,
	})
	require.NoError(t, err)
	require.Equal(t, "acme/backups", rec.StorageRepository)
	require.Equal(t, githubURLOrigin(fake.server.URL), rec.StorageAPIBase)

	// 1. Settings read failure during DeleteBackup must propagate and retain the record.
	repo.mu.Lock()
	repo.getValueErr = errors.New("db unavailable")
	repo.mu.Unlock()
	err = svc.DeleteBackup(ctx, rec.ID)
	require.Error(t, err)
	repo.mu.Lock()
	repo.getValueErr = nil
	repo.mu.Unlock()
	_, err = svc.GetBackupRecord(ctx, rec.ID)
	require.NoError(t, err)

	// 2. Switching repository to repo B must fail closed for repo A downloads & deletes.
	_, err = svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/other-backups",
		Token:      "test-pat-v1",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)
	_, err = svc.GetBackupDownloadURL(ctx, rec.ID)
	require.ErrorIs(t, err, ErrBackupGitHubDestinationMismatch)
	err = svc.DeleteBackup(ctx, rec.ID)
	require.ErrorIs(t, err, ErrBackupGitHubDestinationMismatch)
	_, err = svc.GetBackupRecord(ctx, rec.ID)
	require.NoError(t, err)

	// 3. Clearing GitHub config must fail closed on delete and retain the record.
	require.NoError(t, repo.Set(ctx, settingKeyBackupGitHubConfig, ""))
	err = svc.DeleteBackup(ctx, rec.ID)
	require.ErrorIs(t, err, ErrBackupGitHubNotConfigured)
	_, err = svc.GetBackupRecord(ctx, rec.ID)
	require.NoError(t, err)

	// 4. Multi-instance config refresh + same-repo PAT rotation:
	// Warm svc cache on repo A with v1, then rotate PAT in DB directly (simulating another node).
	_, err = svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-v1",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)
	_, err = svc.GetBackupDownloadURL(ctx, rec.ID)
	require.NoError(t, err) // populates svc.githubStore with test-pat-v1

	fake.mu.Lock()
	fake.expectedToken = "test-pat-v2"
	fake.mu.Unlock()
	encRotatedToken, err := (&plainEncryptor{}).Encrypt("test-pat-v2")
	require.NoError(t, err)
	rawRotated, err := json.Marshal(BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      encRotatedToken,
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)
	require.NoError(t, repo.Set(ctx, settingKeyBackupGitHubConfig, string(rawRotated)))

	// Without calling UpdateGitHubConfig on this instance, cache must detect the rotated PAT and succeed.
	dl, err := svc.GetBackupDownloadURL(ctx, rec.ID)
	require.NoError(t, err)
	require.Contains(t, dl.URL, fake.cdnServer.URL+"/download/")

	// 5. Ambiguous 404 on DELETE when repo is inaccessible must fail instead of returning nil.
	inaccessibleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "Not Found"})
	}))
	defer inaccessibleSrv.Close()
	inaccessibleStore, err := defaultGitHubBackupStoreFactory(ctx, &BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-no-access",
		APIBaseURL: inaccessibleSrv.URL,
	})
	require.NoError(t, err)
	err = inaccessibleStore.Delete(ctx, rec.S3Key)
	require.Error(t, err, "404 delete against inaccessible repository must not succeed")

	// 6. Idempotent 404 delete when repository IS accessible with write permissions succeeds.
	idempotentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backups" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"full_name":   "acme/backups",
				"private":     true,
				"permissions": map[string]bool{"push": true},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "Not Found"})
	}))
	defer idempotentSrv.Close()
	idempotentStore, err := defaultGitHubBackupStoreFactory(ctx, &BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-ok",
		APIBaseURL: idempotentSrv.URL,
	})
	require.NoError(t, err)
	require.NoError(t, idempotentStore.Delete(ctx, rec.S3Key))

	// Finally, deleting with valid rotated token removes the remote asset and record cleanly.
	require.NoError(t, svc.DeleteBackup(ctx, rec.ID))
	_, err = svc.GetBackupRecord(ctx, rec.ID)
	require.ErrorIs(t, err, ErrBackupNotFound)
}

func TestBackupService_GitHub_SplitBackupReportsRolledOverReleaseTag(t *testing.T) {
	allowPrivateAdminOutboundForTest(t)
	ctx := context.Background()
	_, recipient := generateTestAgeRecipient(t)
	fake := newFakeGitHubAPIServer(t, "test-pat-split")

	baseTag := "crit-" + time.Now().Format("2006-01")
	fullAssets := make([]githubReleaseAsset, githubMaxAssetsPerRelease)
	for i := range fullAssets {
		fullAssets[i] = githubReleaseAsset{ID: int64(20000 + i), Name: "old.age"}
	}
	fake.releasesByTag[baseTag] = &githubRelease{
		ID:        3,
		TagName:   baseTag,
		UploadURL: fake.server.URL + "/uploads/repos/acme/backups/releases/3/assets{?name,label}",
		Assets:    fullAssets,
	}

	repo := newMockSettingRepo()
	cfg := &config.Config{
		Database: config.DatabaseConfig{DBName: "sub2api"},
		Backup:   config.BackupConfig{AgeRecipients: []string{recipient}},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
	}
	svc := NewBackupService(repo, cfg, &plainEncryptor{}, nil, &mockDumper{dumpData: []byte(strings.Repeat("-- split payload row\n", 128))})
	svc.partSizeBytes = 128 // force multi-part upload

	_, err := svc.UpdateGitHubConfig(ctx, BackupGitHubConfig{
		Repository: "acme/backups",
		Token:      "test-pat-split",
		TagPrefix:  "crit",
		APIBaseURL: fake.server.URL,
	})
	require.NoError(t, err)

	rec, err := svc.CreateBackupWithOptions(ctx, "manual", 0, BackupOptions{
		StorageProvider: BackupStorageProviderGitHub,
	})
	require.NoError(t, err)
	require.Greater(t, len(rec.Parts), 1)
	require.Equal(t, "acme/backups@"+baseTag+"-p2", rec.StorageLocation)
}
