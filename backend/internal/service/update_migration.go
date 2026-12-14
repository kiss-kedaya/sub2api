package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service/backup"
)

var pendingMigrationMessage = regexp.MustCompile(`database has [1-9][0-9]* pending migration\(s\): `)

func (s *UpdateService) prepareMigration(ctx context.Context, binaryPath, executableDir string) error {
	return s.prepareMigrationWith(ctx, executableDir, func(ctx context.Context, flag string) ([]byte, error) {
		return runUpdateMigrationCommand(ctx, binaryPath, flag)
	})
}

func (s *UpdateService) prepareMigrationWith(ctx context.Context, executableDir string, run func(context.Context, string) ([]byte, error)) error {
	output, err := run(ctx, "-check-migrations")
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !pendingMigrationMessage.Match(output) {
		return fmt.Errorf("check target version's database migrations: %w (see service logs)", err)
	}

	backupPath, err := s.backupBeforeMigration(ctx, executableDir)
	if err != nil {
		return fmt.Errorf("back up database before updating: %w", err)
	}
	slog.Info("database backup saved before update", "path", backupPath)

	if _, err := run(ctx, "-migrate-only"); err != nil {
		return fmt.Errorf("apply target version's database migrations (backup: %s): %w", backupPath, err)
	}
	if _, err := run(ctx, "-check-migrations"); err != nil {
		return fmt.Errorf("verify target version's database migrations (backup: %s): %w", backupPath, err)
	}
	return nil
}

func runUpdateMigrationCommand(ctx context.Context, binaryPath, flag string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binaryPath, flag)
	var output bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stderr, &output)
	cmd.Stderr = cmd.Stdout
	err := cmd.Run()
	return output.Bytes(), err
}

func (s *UpdateService) backupBeforeMigration(ctx context.Context, executableDir string) (string, error) {
	if s.backupDatabase == nil {
		return "", errors.New("database backup is unavailable")
	}
	dir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dir == "" {
		dir = executableDir
		if info, err := os.Stat("/app/data"); err == nil && info.IsDir() {
			dir = "/app/data"
		}
	}
	dir = filepath.Join(dir, "update-backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	pattern := "sub2api-before-update-*.sql.gz"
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
	if err := errors.Join(writeErr, dump.Close()); err != nil {
		return "", err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return "", err
	}
	saved = true
	return file.Name(), nil
}
