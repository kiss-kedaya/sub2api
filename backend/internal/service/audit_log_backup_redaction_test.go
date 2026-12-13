//go:build unit

package service

import (
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/stretchr/testify/require"
)

func TestRedactAuditBody_WipesBackupAgeRecipientsAndPrivateKey(t *testing.T) {
	id, err := age.GenerateX25519Identity()
	require.NoError(t, err)
	secret := id.String()
	require.True(t, strings.HasPrefix(secret, "AGE-SECRET-KEY-"))

	redactedScheduleBody := RedactAuditBody([]byte(`{"enabled":true,"age_recipients":["`+secret+`"],"note":"`+secret+`"}`), "application/json")
	require.NotContains(t, redactedScheduleBody, secret)
	require.Contains(t, redactedScheduleBody, `"age_recipients":"***"`)
	require.Contains(t, redactedScheduleBody, `"note":"***"`)
}
