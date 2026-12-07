//go:build unit

package admin

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestValidateOpsAlertRulePayload_Gateway5xxRate(t *testing.T) {
	t.Parallel()

	makeRaw := func(threshold float64) map[string]json.RawMessage {
		rawThreshold, err := json.Marshal(threshold)
		require.NoError(t, err)
		return map[string]json.RawMessage{
			"name":              json.RawMessage(`"网关自产 5xx 占比极高"`),
			"metric_type":       json.RawMessage(`"` + service.OpsMetricGateway5xxRate + `"`),
			"operator":          json.RawMessage(`">"`),
			"threshold":         rawThreshold,
			"severity":          json.RawMessage(`"P0"`),
			"window_minutes":    json.RawMessage(`5`),
			"sustained_minutes": json.RawMessage(`2`),
		}
	}

	got, err := validateOpsAlertRulePayload(makeRaw(10))
	require.NoError(t, err)
	require.Equal(t, service.OpsMetricGateway5xxRate, got.MetricType)
	require.Equal(t, 10.0, got.Threshold)
	require.Equal(t, "P0", got.Severity)

	_, err = validateOpsAlertRulePayload(makeRaw(0))
	require.NoError(t, err)

	_, err = validateOpsAlertRulePayload(makeRaw(100))
	require.NoError(t, err)

	_, err = validateOpsAlertRulePayload(makeRaw(-0.1))
	require.ErrorContains(t, err, "between 0 and 100")

	_, err = validateOpsAlertRulePayload(makeRaw(100.1))
	require.ErrorContains(t, err, "between 0 and 100")
}
