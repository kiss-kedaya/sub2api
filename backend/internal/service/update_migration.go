package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/backup"
)

const (
	// Stage sub-budgets for validate-mode online updates.
	// Together they partition systemUpdateTimeout (30m) so a slow download or
	// pg_dump cannot starve -migrate-only, whose own internal context timeout
	// in cmd/server/main.go is 10m. Keeping defaultUpdateMigrateTimeout (10m30s)
	// strictly above the child's 10m internal deadline ensures the child cancels
	// PostgreSQL queries gracefully before exec.CommandContext sends SIGKILL.
	defaultUpdateDownloadTimeout       = 10 * time.Minute
	defaultUpdateMigrationCheckTimeout = 1 * time.Minute
	defaultUpdateBackupTimeout         = 6 * time.Minute
	defaultUpdateMigrateTimeout        = 10*time.Minute + 30*time.Second
	defaultUpdateMinMigrationBudget    = 12 * time.Minute

	// defaultUpdateBackupRetention is the number of pre-migration backups kept
	// in DATA_DIR/update-backups/ after a new backup succeeds.
	defaultUpdateBackupRetention = 5

	// updateMigrationOutputCapBytes bounds the tail captured from the initial
	// -check-migrations command so verbose startup logs cannot grow memory
	// unboundedly while preserving the trailing pending-migrations diagnostic.
	updateMigrationOutputCapBytes = 64 * 1024

	updateBackupFilePrefix = "sub2api-before-update-"
)

var pendingMigrationMessage = regexp.MustCompile(`database has [1-9][0-9]* pending migration\(s\): `)

func (s *UpdateService) effectiveDownloadTimeout() time.Duration {
	if s.downloadTimeout > 0 {
		return s.downloadTimeout
	}
	return defaultUpdateDownloadTimeout
}

func (s *UpdateService) effectiveMigrationCheckTimeout() time.Duration {
	if s.migrationCheckTimeout > 0 {
		return s.migrationCheckTimeout
	}
	return defaultUpdateMigrationCheckTimeout
}

func (s *UpdateService) effectiveBackupTimeout() time.Duration {
	if s.backupTimeout > 0 {
		return s.backupTimeout
	}
	return defaultUpdateBackupTimeout
}

func (s *UpdateService) effectiveMigrateTimeout() time.Duration {
	if s.migrateTimeout > 0 {
		return s.migrateTimeout
	}
	return defaultUpdateMigrateTimeout
}

func (s *UpdateService) effectiveMinMigrationBudget() time.Duration {
	if s.minMigrationBudget > 0 {
		return s.minMigrationBudget
	}
	return defaultUpdateMinMigrationBudget
}

func (s *UpdateService) effectiveBackupRetention() int {
	if s.backupRetention > 0 {
		return s.backupRetention
	}
	return defaultUpdateBackupRetention
}

func (s *UpdateService) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *UpdateService) remainingUntil(deadline time.Time) time.Duration {
	return deadline.Sub(s.currentTime())
}

func (s *UpdateService) pinnedDatabaseConfig() config.DatabaseConfig {
	db := s.databaseConfig
	if strings.TrimSpace(db.MigrationMode) == "" {
		db.MigrationMode = strings.TrimSpace(s.migrationMode)
	}
	return db
}

func (s *UpdateService) verifyDatabaseConfigUnchanged() error {
	if !s.databaseConfigConfigured && s.loadDatabaseConfig == nil {
		return errors.New("startup database configuration is unavailable; restart the service before updating")
	}
	loader := s.loadDatabaseConfig
	if loader == nil {
		loader = config.LoadCurrentDatabaseConfig
	}
	current, err := loader()
	if err != nil {
		slog.Warn("failed to verify current database configuration before update", "error", err)
		return errors.New("unable to verify current database configuration from disk; fix the configuration and restart the service before updating")
	}

	startup := s.pinnedDatabaseConfig()
	startupMode := strings.ToLower(strings.TrimSpace(startup.MigrationMode))
	if !startup.ConnectionEqual(current) || (startupMode != "" && current.MigrationMode != startupMode) {
		slog.Warn("database configuration drifted since service startup; aborting online update",
			"startup_host", startup.Host,
			"current_host", current.Host,
			"startup_port", startup.Port,
			"current_port", current.Port,
			"startup_user", startup.User,
			"current_user", current.User,
			"startup_dbname", startup.DBName,
			"current_dbname", current.DBName,
			"startup_sslmode", startup.SSLMode,
			"current_sslmode", current.SSLMode,
			"startup_migration_mode", startupMode,
			"current_migration_mode", current.MigrationMode,
		)
		return errors.New("database configuration changed since service startup; restart the service before updating")
	}
	return nil
}

func pinDatabaseEnv(baseEnv []string, db config.DatabaseConfig) []string {
	env := make([]string, 0, len(baseEnv)+7)
	for _, entry := range baseEnv {
		key := entry
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			key = entry[:idx]
		}
		switch strings.ToUpper(key) {
		case "DATABASE_HOST",
			"DATABASE_PORT",
			"DATABASE_USER",
			"DATABASE_PASSWORD",
			"DATABASE_DBNAME",
			"DATABASE_SSLMODE",
			"DATABASE_MIGRATION_MODE":
			continue
		default:
			env = append(env, entry)
		}
	}
	if db.Host != "" {
		env = append(env, "DATABASE_HOST="+db.Host)
	}
	if db.Port > 0 {
		env = append(env, "DATABASE_PORT="+strconv.Itoa(db.Port))
	}
	if db.User != "" {
		env = append(env, "DATABASE_USER="+db.User)
	}
	if db.Password != "" {
		env = append(env, "DATABASE_PASSWORD="+db.Password)
	}
	if db.DBName != "" {
		env = append(env, "DATABASE_DBNAME="+db.DBName)
	}
	if db.SSLMode != "" {
		env = append(env, "DATABASE_SSLMODE="+db.SSLMode)
	}
	if mode := strings.ToLower(strings.TrimSpace(db.MigrationMode)); mode != "" {
		env = append(env, "DATABASE_MIGRATION_MODE="+mode)
	}
	return env
}

// cappedTailBuffer retains at most the last max bytes written to it while never
// allowing its backing slice to grow beyond max.
type cappedTailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newCappedTailBuffer(maxBytes int) *cappedTailBuffer {
	return &cappedTailBuffer{max: maxBytes}
}

func (b *cappedTailBuffer) Write(p []byte) (int, error) {
	if b.max <= 0 || len(p) == 0 {
		return len(p), nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(p) >= b.max {
		if cap(b.buf) < b.max {
			b.buf = make([]byte, b.max)
		} else {
			b.buf = b.buf[:b.max]
		}
		copy(b.buf, p[len(p)-b.max:])
		return len(p), nil
	}

	overflow := len(b.buf) + len(p) - b.max
	if overflow > 0 {
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:len(b.buf)-overflow]
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *cappedTailBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, len(b.buf))
	copy(out, b.buf)
	return out
}

func (s *UpdateService) prepareMigration(ctx context.Context, binaryPath, executableDir string) error {
	pinnedEnv := pinDatabaseEnv(os.Environ(), s.pinnedDatabaseConfig())
	return s.prepareMigrationWith(ctx, executableDir, func(runCtx context.Context, flag string, captureOutput bool) ([]byte, error) {
		return runUpdateMigrationCommand(runCtx, binaryPath, flag, pinnedEnv, captureOutput)
	})
}

func (s *UpdateService) prepareMigrationWith(
	ctx context.Context,
	executableDir string,
	run func(ctx context.Context, flag string, captureOutput bool) ([]byte, error),
) error {
	if err := s.verifyDatabaseConfigUnchanged(); err != nil {
		return err
	}

	checkCtx, cancelCheck := context.WithTimeout(ctx, s.effectiveMigrationCheckTimeout())
	output, err := run(checkCtx, "-check-migrations", true)
	checkCtxErr := checkCtx.Err()
	cancelCheck()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if checkCtxErr != nil {
		return fmt.Errorf("check target version's database migrations: %w (see service logs)", checkCtxErr)
	}
	if !pendingMigrationMessage.Match(output) {
		return fmt.Errorf("check target version's database migrations: %w (see service logs)", err)
	}

	minBudget := s.effectiveMinMigrationBudget()
	backupBudget := s.effectiveBackupTimeout()
	if deadline, ok := ctx.Deadline(); ok {
		remaining := s.remainingUntil(deadline)
		if remaining <= minBudget {
			return fmt.Errorf(
				"insufficient remaining update timeout budget before database backup and migration (%s remaining, require more than %s)",
				remaining.Round(time.Second), minBudget.Round(time.Second),
			)
		}
		if available := remaining - minBudget; available < backupBudget {
			backupBudget = available
		}
	}

	// Validate age recipients before taking the PostgreSQL advisory lock or
	// starting pg_dump so misconfiguration fails immediately.
	if err := backup.ValidateUpgradeArchiveConfig(s.backupConfig); err != nil {
		return fmt.Errorf("back up database before updating: %w", err)
	}

	backupCtx, cancelBackup := context.WithTimeout(ctx, backupBudget)
	backupPath, err := s.backupBeforeMigration(backupCtx, executableDir)
	cancelBackup()
	if err != nil {
		return fmt.Errorf("back up database before updating: %w", err)
	}
	slog.Info("database backup saved before update", "path", backupPath)

	// Re-check disk config right before -migrate-only to close TOCTOU during
	// pg_dump (especially when startup database password is empty, which Viper's
	// AutomaticEnv ignores in environment variables).
	if err := s.verifyDatabaseConfigUnchanged(); err != nil {
		return fmt.Errorf("%w (backup: %s)", err, backupPath)
	}

	// Ensure sufficient remaining deadline budget before starting -migrate-only
	// so the parent context does not SIGKILL the child mid-migration (e.g.
	// leaving INVALID concurrent indexes from _notx.sql migrations).
	if deadline, ok := ctx.Deadline(); ok {
		remaining := s.remainingUntil(deadline)
		if remaining < minBudget {
			return fmt.Errorf(
				"insufficient remaining update timeout budget to run migrations safely (%s remaining, require at least %s; backup: %s)",
				remaining.Round(time.Second), minBudget.Round(time.Second), backupPath,
			)
		}
	}

	migrateCtx, cancelMigrate := context.WithTimeout(ctx, s.effectiveMigrateTimeout())
	_, err = run(migrateCtx, "-migrate-only", false)
	cancelMigrate()
	if err != nil {
		return fmt.Errorf("apply target version's database migrations (backup: %s): %w (see service logs)", backupPath, err)
	}

	verifyCtx, cancelVerify := context.WithTimeout(ctx, s.effectiveMigrationCheckTimeout())
	_, err = run(verifyCtx, "-check-migrations", false)
	cancelVerify()
	if err != nil {
		return fmt.Errorf("verify target version's database migrations (backup: %s): %w (see service logs)", backupPath, err)
	}
	return nil
}

func runUpdateMigrationCommand(ctx context.Context, binaryPath, flag string, env []string, captureOutput bool) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binaryPath, flag)
	if len(env) > 0 {
		cmd.Env = env
	}
	if captureOutput {
		output := newCappedTailBuffer(updateMigrationOutputCapBytes)
		w := io.MultiWriter(os.Stderr, output)
		cmd.Stdout = w
		cmd.Stderr = w
		err := cmd.Run()
		return output.Bytes(), err
	}
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	return nil, cmd.Run()
}

func resolveUpdateBackupBaseDir(executableDir string) string {
	dir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dir != "" {
		return dir
	}
	if info, err := os.Stat("/app/data"); err == nil && info.IsDir() {
		return "/app/data"
	}
	return executableDir
}

func ensureSafeUpdateBackupDir(dir string) error {
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("update backup directory must not be a symlink: %s", dir)
		}
		if !info.IsDir() {
			return fmt.Errorf("update backup path is not a directory: %s", dir)
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("update backup directory must not be a symlink: %s", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("update backup path is not a directory: %s", dir)
	}
	return nil
}

func isManagedUpdateBackupName(name string) bool {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return false
	}
	if !strings.HasPrefix(name, updateBackupFilePrefix) {
		return false
	}
	return strings.HasSuffix(name, ".sql.gz") || strings.HasSuffix(name, ".sql.gz.age")
}

func pruneUpdateBackups(dir, keepPath string, retain int) {
	if retain <= 0 {
		retain = defaultUpdateBackupRetention
	}
	if filepath.Clean(filepath.Dir(keepPath)) != filepath.Clean(dir) {
		return
	}
	keepBase := filepath.Base(keepPath)

	entries, err := os.ReadDir(dir)
	if err != nil {
		slog.Warn("failed to list update backups for retention pruning", "dir", dir, "error", err)
		return
	}

	type backupCandidate struct {
		name    string
		modTime time.Time
	}
	candidates := make([]backupCandidate, 0, len(entries))
	for _, entry := range entries {
		entryType := entry.Type()
		if entryType&os.ModeSymlink != 0 || !entryType.IsRegular() {
			continue
		}
		name := entry.Name()
		if name == keepBase || !isManagedUpdateBackupName(name) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		candidates = append(candidates, backupCandidate{
			name:    name,
			modTime: info.ModTime(),
		})
	}

	keepOthers := retain - 1
	if keepOthers < 0 {
		keepOthers = 0
	}
	if len(candidates) <= keepOthers {
		return
	}

	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.After(candidates[j].modTime)
		}
		return candidates[i].name > candidates[j].name
	})

	for _, victim := range candidates[keepOthers:] {
		target := filepath.Join(dir, victim.name)
		if removeErr := os.Remove(target); removeErr != nil && !os.IsNotExist(removeErr) {
			slog.Warn("failed to prune old update backup", "path", target, "error", removeErr)
		}
	}
}

func (s *UpdateService) backupBeforeMigration(ctx context.Context, executableDir string) (string, error) {
	if s.backupDatabase == nil {
		return "", errors.New("database backup is unavailable")
	}
	dir := filepath.Join(resolveUpdateBackupBaseDir(executableDir), "update-backups")
	if err := ensureSafeUpdateBackupDir(dir); err != nil {
		return "", err
	}

	stamp := s.currentTime().UTC().Format("20060102T150405Z")
	pattern := fmt.Sprintf("%s%s-*.sql.gz", updateBackupFilePrefix, stamp)
	if len(s.backupConfig.AgeRecipients) > 0 {
		pattern += ".age"
	}
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	saved := false
	defer func() {
		if !saved {
			_ = file.Close()
			_ = os.Remove(file.Name())
		}
	}()

	dumpCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	dump, err := s.backupDatabase(dumpCtx)
	if err != nil {
		return "", err
	}
	writeErr := backup.WriteUpgradeArchive(file, dump, s.backupConfig)
	if writeErr != nil {
		cancel()
	}
	// dump.Close() waits for pg_dump and releases the shared PostgreSQL
	// migration advisory lock strictly before -migrate-only can run.
	if err := errors.Join(writeErr, dump.Close()); err != nil {
		return "", err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return "", err
	}
	saved = true

	// Best-effort retention pruning: never delete the newly created backup or
	// fail the upgrade if pruning encounters a filesystem warning.
	pruneUpdateBackups(dir, file.Name(), s.effectiveBackupRetention())
	return file.Name(), nil
}
