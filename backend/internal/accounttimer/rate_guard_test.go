package accounttimer

import (
	"strings"
	"testing"
)

func TestRateGuardPauseHelpersShapeSQL(t *testing.T) {
	if !strings.Contains(RateGuardPauseSQL, "extra->'upstream_rate_guard_pause'") {
		t.Fatalf("predicate must read the rate-guard marker key: %s", RateGuardPauseSQL)
	}
	if got := RateGuardPauseClearExpr("extra"); got != "(COALESCE(extra, '{}'::jsonb) - 'upstream_rate_guard_pause')" {
		t.Fatalf("unexpected clear expr: %s", got)
	}
}

func TestHasRateGuardPause(t *testing.T) {
	if HasRateGuardPause(nil) || HasRateGuardPause(map[string]any{}) || HasRateGuardPause(map[string]any{RateGuardPauseExtraKey: true}) {
		t.Fatal("only an object marker counts as a rate-guard pause")
	}
	if !HasRateGuardPause(map[string]any{RateGuardPauseExtraKey: map[string]any{"reason": "exceeded_custom_threshold"}}) {
		t.Fatal("object marker must be detected")
	}
}

func TestRecurringOpenRespectsRateGuardPauseMarker(t *testing.T) {
	if !strings.Contains(recurringOpenUpdateSQL, "AND NOT "+RateGuardPauseSQL) {
		t.Fatalf("recurring open must skip rate-guard pauses: %s", recurringOpenUpdateSQL)
	}
}

func TestManualSwitchOpenClearsRateGuardPauseMarker(t *testing.T) {
	if !strings.Contains(manualSwitchExtraSQL, "- 'upstream_rate_guard_pause'") {
		t.Fatalf("manual open must clear rate-guard pause marker: %s", manualSwitchExtraSQL)
	}
}
