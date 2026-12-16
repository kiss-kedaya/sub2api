//go:build unit

package backup

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSplitBackupFile_ReassemblesExactBytes(t *testing.T) {
	src := writeBackupArchiveFixture(t, []byte("0123456789abcdefg"))
	parts, err := splitBackupFile(src, 5)
	require.NoError(t, err)
	require.Len(t, parts, 4)

	var got bytes.Buffer
	for i, part := range parts {
		require.Equal(t, i+1, part.Index)
		require.LessOrEqual(t, part.SizeBytes, int64(5))
		data, readErr := os.ReadFile(part.Path)
		require.NoError(t, readErr)
		require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(data)), part.SHA256)
		_, _ = got.Write(data)
	}
	require.Equal(t, []byte("0123456789abcdefg"), got.Bytes())
}

func TestSplitBackupFile_RejectsInvalidInput(t *testing.T) {
	src := writeBackupArchiveFixture(t, []byte("data"))

	_, err := splitBackupFile(src, 0)
	require.Error(t, err)

	empty := writeBackupArchiveFixture(t, nil)
	_, err = splitBackupFile(empty, 5)
	require.Error(t, err)

	_, err = splitBackupFile(filepathForMissingBackupArchive(t), 5)
	require.Error(t, err)
}

func writeBackupArchiveFixture(t *testing.T, content []byte) string {
	t.Helper()
	path := filepathForBackupArchive(t)
	require.NoError(t, os.WriteFile(path, content, 0o600))
	return path
}

func filepathForBackupArchive(t *testing.T) string {
	t.Helper()
	return t.TempDir() + "/archive.gz"
}

func filepathForMissingBackupArchive(t *testing.T) string {
	t.Helper()
	return t.TempDir() + "/missing.gz"
}

func TestWriteUpgradeArchive_RejectsEmptyStream(t *testing.T) {
	var dst bytes.Buffer
	err := WriteUpgradeArchive(&dst, strings.NewReader(""), config.BackupConfig{})
	require.Error(t, err)
	require.ErrorIs(t, err, io.EOF)
	require.Zero(t, dst.Len())
}

func TestWriteUpgradeArchive_GzipRoundTrip(t *testing.T) {
	payload := "-- PostgreSQL dump\nCREATE TABLE t (id int);\nINSERT INTO t VALUES (1);\n"
	var dst bytes.Buffer
	err := WriteUpgradeArchive(&dst, strings.NewReader(payload), config.BackupConfig{})
	require.NoError(t, err)

	gzr, err := gzip.NewReader(&dst)
	require.NoError(t, err)
	defer func() { _ = gzr.Close() }()

	got, err := io.ReadAll(gzr)
	require.NoError(t, err)
	require.Equal(t, payload, string(got))
}

func TestWriteUpgradeArchive_EnforcesMaxArchiveBytes(t *testing.T) {
	// Generate incompressible-ish bytes large enough to exceed a small compressed cap.
	var payload strings.Builder
	for i := 0; i < 4096; i++ {
		fmt.Fprintf(&payload, "INSERT INTO items VALUES (%d, '%x');\n", i, sha256.Sum256([]byte(fmt.Sprintf("row-%d", i))))
	}

	var dst bytes.Buffer
	err := WriteUpgradeArchive(&dst, strings.NewReader(payload.String()), config.BackupConfig{
		MaxArchiveBytes: 256,
	})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrBackupArchiveTooLarge)
}

func TestWriteUpgradeArchive_AgeEncryptionRoundTrip(t *testing.T) {
	identity, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	payload := "-- Encrypted upgrade snapshot\nSELECT 42;\n"
	var dst bytes.Buffer
	err = WriteUpgradeArchive(&dst, strings.NewReader(payload), config.BackupConfig{
		AgeRecipients: []string{identity.Recipient().String()},
	})
	require.NoError(t, err)
	require.NotContains(t, dst.String(), "SELECT 42")

	dec, err := age.Decrypt(bytes.NewReader(dst.Bytes()), identity)
	require.NoError(t, err)
	gzr, err := gzip.NewReader(dec)
	require.NoError(t, err)
	defer func() { _ = gzr.Close() }()

	got, err := io.ReadAll(gzr)
	require.NoError(t, err)
	require.Equal(t, payload, string(got))
}

func TestValidateAndWriteUpgradeArchive_RejectsInvalidAndPrivateAgeKeys(t *testing.T) {
	identity, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	privCfg := config.BackupConfig{AgeRecipients: []string{identity.String()}}
	require.ErrorIs(t, ValidateUpgradeArchiveConfig(privCfg), ErrBackupAgePrivateKeyForbidden)

	var dst bytes.Buffer
	err = WriteUpgradeArchive(&dst, strings.NewReader("SELECT 1;"), privCfg)
	require.ErrorIs(t, err, ErrBackupAgePrivateKeyForbidden)

	invalidCfg := config.BackupConfig{AgeRecipients: []string{"not-an-age-recipient"}}
	require.Error(t, ValidateUpgradeArchiveConfig(invalidCfg))
	require.Error(t, WriteUpgradeArchive(&dst, strings.NewReader("SELECT 1;"), invalidCfg))
}
