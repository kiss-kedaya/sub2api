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

func TestBalancePauseHelpersAndRecurringGuard(t *testing.T) {
	if !strings.Contains(BalancePauseSQL, "extra->'upstream_balance_pause'") {
		t.Fatalf("predicate must read the balance-pause marker key: %s", BalancePauseSQL)
	}
	if got := BalancePauseClearExpr("extra"); got != "(COALESCE(extra, '{}'::jsonb) - 'upstream_balance_pause')" {
		t.Fatalf("unexpected clear expr: %s", got)
	}
	if HasBalancePause(nil) || HasBalancePause(map[string]any{}) || HasBalancePause(map[string]any{BalancePauseExtraKey: true}) {
		t.Fatal("only an object marker counts as a balance pause")
	}
	if !HasBalancePause(map[string]any{BalancePauseExtraKey: map[string]any{"reason": "low_balance"}}) {
		t.Fatal("object balance pause marker must be detected")
	}
	if !strings.Contains(recurringOpenUpdateSQL, "AND NOT "+BalancePauseSQL) {
		t.Fatalf("recurring open must skip low-balance pauses: %s", recurringOpenUpdateSQL)
	}
	if !strings.Contains(manualSwitchExtraSQL, "- 'upstream_balance_pause'") {
		t.Fatalf("manual open must clear balance pause marker: %s", manualSwitchExtraSQL)
	}
	if !strings.Contains(timerManualOffExtraSQL, "- 'upstream_balance_pause'") {
		t.Fatalf("timer open must clear balance pause marker: %s", timerManualOffExtraSQL)
	}
}
