// Command cryptopay-sidecar is the standalone extraction entrypoint for the
// internal/cryptopay domain module. It compiles and links under CGO_ENABLED=0
// with zero imports of internal/service, internal/handler, internal/server,
// internal/payment, internal/config, internal/notify, internal/repository, or ent.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	_ "github.com/lib/pq"
)

const defaultListenAddr = "127.0.0.1:8408"

// sqlSettingStore implements cryptopay.SettingStore, AtomicSettingStore, and
// DirectDBSettingStore directly against PostgreSQL's settings table so the
// standalone sidecar needs no internal/service dependency.
type sqlSettingStore struct {
	db *sql.DB
}

var (
	_ cryptopay.SettingStore         = (*sqlSettingStore)(nil)
	_ cryptopay.AtomicSettingStore   = (*sqlSettingStore)(nil)
	_ cryptopay.DirectDBSettingStore = (*sqlSettingStore)(nil)
)

func (s *sqlSettingStore) GetCryptoSetting(ctx context.Context, key string) (string, error) {
	return s.GetCryptoSettingUncached(ctx, key)
}

func (s *sqlSettingStore) GetCryptoSettingUncached(ctx context.Context, key string) (string, error) {
	if s == nil || s.db == nil {
		return "", cryptopay.ErrAtomicSettingUnavailable
	}
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", cryptopay.ErrSettingNotFound
	}
	return value, err
}

func (s *sqlSettingStore) SetCryptoSetting(ctx context.Context, key, value string) error {
	if err := cryptopay.CheckWritable(); err != nil {
		return err
	}
	if s == nil || s.db == nil {
		return errors.New("setting store unavailable")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings (key, value, updated_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`,
		key, value)
	return err
}

func (s *sqlSettingStore) CompareAndSwapCryptoSetting(ctx context.Context, key string, expected *string, value string) (bool, error) {
	if err := cryptopay.CheckWritable(); err != nil {
		return false, err
	}
	if s == nil || s.db == nil {
		return false, cryptopay.ErrAtomicSettingUnavailable
	}
	var (
		res sql.Result
		err error
	)
	if expected == nil {
		res, err = s.db.ExecContext(ctx, `
			INSERT INTO settings (key, value, updated_at)
			VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO NOTHING`, key, value)
	} else {
		res, err = s.db.ExecContext(ctx, `
			UPDATE settings SET value = $2, updated_at = NOW()
			 WHERE key = $1 AND value = $3`, key, value, *expected)
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *sqlSettingStore) UsesPrimarySettingsTable() bool {
	return s != nil && s.db != nil
}

func newHealthMux(svc *cryptopay.Service) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":           "ok",
			"instance_enabled": cryptopay.InstanceEnabled(),
			"read_only":        cryptopay.ReadOnly(),
		})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enabled := false
		if svc != nil {
			enabled = svc.Config().Enabled
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ready",
			"channel_enabled": enabled,
		})
	})
	return mux
}

func main() {
	if err := run(); err != nil {
		slog.Error("cryptopay-sidecar exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	checkOnly := flag.Bool("check-only", false, "verify standalone cryptopay wiring and exit without opening external connections")
	listenAddr := flag.String("listen", envOrDefault("CRYPTOPAY_LISTEN_ADDR", defaultListenAddr), "HTTP health listen address")
	flag.Parse()

	if *checkOnly {
		slog.Info("cryptopay-sidecar standalone check passed",
			"instance_enabled", cryptopay.InstanceEnabled(),
			"read_only", cryptopay.ReadOnly(),
			"background_jobs_disabled", cryptopay.BackgroundJobsDisabled(),
		)
		return nil
	}

	if err := checkSidecarWorkerSafety(); err != nil {
		return err
	}

	dsn := strings.TrimSpace(os.Getenv("CRYPTOPAY_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if dsn == "" {
		return errors.New("CRYPTOPAY_DSN or DATABASE_URL is required")
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	pingCtx, cancelPing := context.WithTimeout(context.Background(), 5*time.Second)
	err = db.PingContext(pingCtx)
	cancelPing()
	if err != nil {
		return err
	}

	store := &sqlSettingStore{db: db}
	addrSvc := cryptopay.NewAddressService(db)
	masterKey := strings.TrimSpace(os.Getenv("TOTP_ENCRYPTION_KEY"))
	svc := cryptopay.NewService(db, store, nil, addrSvc, cryptopay.ServiceOptions{
		MasterKey: masterKey,
	})
	defer svc.Close()

	srv := &http.Server{
		Addr:              *listenAddr,
		Handler:           newHealthMux(svc),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("cryptopay-sidecar listening", "addr", *listenAddr)
		if serveErr := srv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	select {
	case <-sigCtx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Warn("http shutdown failed", "error", err)
		}
		return nil
	case serveErr := <-errCh:
		return serveErr
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// checkSidecarWorkerSafety fails closed until a remote BalanceOrderHost is
// wired into the standalone sidecar: live scanning without a creditor must
// never start against a production database.
func checkSidecarWorkerSafety() error {
	if cryptopay.ReadOnly() || cryptopay.BackgroundJobsDisabled() || !cryptopay.InstanceEnabled() {
		return nil
	}
	return errors.New("cryptopay-sidecar has no BalanceOrderHost wired yet; set CRYPTO_INSTANCE_ENABLED=false, SUB2API_DISABLE_BACKGROUND_JOBS=true, or CRYPTO_ADMIN_TEST_MODE=true")
}
