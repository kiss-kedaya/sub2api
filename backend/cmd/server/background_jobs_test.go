package main

import (
	"context"
	"testing"
)

func TestStartOptionalBackgroundServicesDisabled(t *testing.T) {
	t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "true")
	promptAuditStarted := false

	startOptionalBackgroundServices(
		func(context.Context) error { promptAuditStarted = true; return nil },
	)

	if promptAuditStarted {
		t.Fatalf("background services started with disable switch: prompt_audit=%t", promptAuditStarted)
	}
}

func TestStartOptionalBackgroundServicesDefault(t *testing.T) {
	t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "")
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	promptAuditStarted := false

	startOptionalBackgroundServices(
		func(context.Context) error { promptAuditStarted = true; return nil },
	)

	if !promptAuditStarted {
		t.Fatalf("background services did not preserve default startup: prompt_audit=%t", promptAuditStarted)
	}
}

func TestCryptoAdminTestModeDisablesOptionalBackgroundServices(t *testing.T) {
	t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "false")
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	promptAuditStarted := false

	startOptionalBackgroundServices(
		func(context.Context) error { promptAuditStarted = true; return nil },
	)

	if promptAuditStarted {
		t.Fatalf("test-mode background services started: prompt_audit=%t", promptAuditStarted)
	}
}
