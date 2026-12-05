package accounttimer

import (
	"strings"
	"testing"
)

func TestManualOffHelpersShapeSQL(t *testing.T) {
	if !strings.Contains(ManualOffSQL, "extra->'schedulable_manual_off'") {
		t.Fatalf("predicate must read the marker key: %s", ManualOffSQL)
	}
	if got := ManualOffClearExpr("extra"); got != "(COALESCE(extra, '{}'::jsonb) - 'schedulable_manual_off')" {
		t.Fatalf("unexpected clear expr: %s", got)
	}
	stamp := ManualOffStampExpr("extra", "$2", "$4", "manual")
	for _, want := range []string{"jsonb_set(COALESCE(extra, '{}'::jsonb), '{schedulable_manual_off}'", "($2)::timestamptz", "($4)::bigint", "'source', 'manual'"} {
		if !strings.Contains(stamp, want) {
			t.Fatalf("stamp expr missing %q: %s", want, stamp)
		}
	}
}

func TestHasManualOff(t *testing.T) {
	if HasManualOff(nil) || HasManualOff(map[string]any{}) || HasManualOff(map[string]any{ManualOffExtraKey: true}) {
		t.Fatal("only an object marker counts as a manual pause")
	}
	if !HasManualOff(map[string]any{ManualOffExtraKey: map[string]any{"at": "2026-12-05T00:00:00Z"}}) {
		t.Fatal("object marker must be detected")
	}
}

// Timer "close" must leave an operator-owned pause and timer "open" must end it,
// so automatic recovery after a scheduled close cannot reopen the account.
func TestTimerExecutionTogglesManualOffMarker(t *testing.T) {
	if !strings.HasPrefix(timerManualOffExtraSQL, "CASE WHEN $1 THEN (COALESCE(extra, '{}'::jsonb) - 'schedulable_manual_off')") {
		t.Fatalf("open must clear the marker: %s", timerManualOffExtraSQL)
	}
	if !strings.Contains(timerManualOffExtraSQL, "'source', 'timer'") {
		t.Fatalf("close must stamp a timer-owned marker: %s", timerManualOffExtraSQL)
	}
	if !strings.Contains(manualSwitchExtraSQL, "($4)::bigint") {
		t.Fatalf("manual switch must record the actor: %s", manualSwitchExtraSQL)
	}
}

// Recurring schedules never reopen an account the operator paused by hand.
func TestRecurringOpenRespectsManualOffMarker(t *testing.T) {
	if !strings.Contains(recurringOpenUpdateSQL, "AND NOT "+ManualOffSQL) {
		t.Fatalf("recurring open must skip manual pauses: %s", recurringOpenUpdateSQL)
	}
}
