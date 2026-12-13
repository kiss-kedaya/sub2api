//go:build unit

package service

import (
	"os"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service/email"
)

// TestMain enables loopback targets across package service unit tests for local
// fake SMTP/HTTP servers while production defaults deny private targets.
func TestMain(m *testing.M) {
	email.SetSMTPAllowPrivateTargetsForTest(true)
	restoreAdminOutbound := SetAdminOutboundAllowPrivateForTest(true)
	SetAccountTestAllowPrivateTargetsForTest(true)
	previousCatalogURL, hadCatalogURL := os.LookupEnv("SUB2API_MODEL_CATALOG_URL")
	_ = os.Setenv("SUB2API_MODEL_CATALOG_URL", "off")
	code := m.Run()
	if hadCatalogURL {
		_ = os.Setenv("SUB2API_MODEL_CATALOG_URL", previousCatalogURL)
	} else {
		_ = os.Unsetenv("SUB2API_MODEL_CATALOG_URL")
	}
	email.SetSMTPAllowPrivateTargetsForTest(false)
	SetAccountTestAllowPrivateTargetsForTest(false)
	restoreAdminOutbound()
	os.Exit(code)
}
