// Package mode holds the local shared-database review safety gate.
package mode

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

var ErrReadOnly = errors.New("cryptopay is read-only in CRYPTO_ADMIN_TEST_MODE")

// TestInstance deliberately fails closed for malformed nonempty values.
// Startup isolation and background-job suppression apply even when writes
// have been explicitly enabled for a shared-database test instance.
func TestInstance() bool {
	raw := strings.TrimSpace(os.Getenv("CRYPTO_ADMIN_TEST_MODE"))
	if raw == "" {
		return false
	}
	enabled, err := strconv.ParseBool(raw)
	return err != nil || enabled
}

// ReadOnly is lifted only by two explicit valid deployment values. Neither
// malformed test mode nor a malformed write switch may unlock production data.
// Shared settings and HTTP requests cannot change these process-local gates.
func ReadOnly() bool {
	if !TestInstance() {
		return false
	}
	test, testErr := strconv.ParseBool(strings.TrimSpace(os.Getenv("CRYPTO_ADMIN_TEST_MODE")))
	write, writeErr := strconv.ParseBool(strings.TrimSpace(os.Getenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED")))
	return testErr != nil || !test || writeErr != nil || !write
}

func CheckWritable() error {
	if ReadOnly() {
		return ErrReadOnly
	}
	return nil
}

// InstanceEnabled reports whether this host runs crypto background work
// (chain scanning, pool maintenance and the admin console). Absent value
// preserves existing installations; malformed values fail closed.
func InstanceEnabled() bool {
	raw := strings.TrimSpace(os.Getenv("CRYPTO_INSTANCE_ENABLED"))
	if raw == "" {
		return true
	}
	enabled, err := strconv.ParseBool(raw)
	return err == nil && enabled
}

// BackgroundJobsDisabled reports whether this process must leave proactive
// maintenance and shared work queues to production workers. Test mode is
// always read-only for background work, even if the explicit switch is omitted.
func BackgroundJobsDisabled() bool {
	return TestInstance() || parseEnvBool(os.Getenv("SUB2API_DISABLE_BACKGROUND_JOBS"))
}

func parseEnvBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
