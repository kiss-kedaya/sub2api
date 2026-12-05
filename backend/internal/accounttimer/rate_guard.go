package accounttimer

// RateGuardPauseExtraKey marks an automatic scheduling pause recorded when an
// account's upstream rate multiplier exceeded its configured selling-price or
// custom threshold (#877).
//
// Like ManualOffExtraKey, it is server-owned and prevents automatic recovery
// paths (error recovery, quality/admission resumes, recurring schedules, full-row
// writers) from silently reopening a still-violating account. Unlike
// ManualOffExtraKey, the rate guard evaluator may clear it and resume scheduling
// once the upstream rate returns within bounds (unless ManualOffExtraKey or
// another pause still holds).
const RateGuardPauseExtraKey = "upstream_rate_guard_pause"

// RateGuardPauseSQL is a boolean SQL predicate over the unqualified
// accounts.extra column reporting whether the row is paused by the upstream rate
// guard.
const RateGuardPauseSQL = "COALESCE(jsonb_typeof(extra->'" + RateGuardPauseExtraKey + "')='object', FALSE)"

// RateGuardPauseClearExpr removes the rate-guard pause marker from an
// accounts.extra expression.
func RateGuardPauseClearExpr(extraExpr string) string {
	return "(COALESCE(" + extraExpr + ", '{}'::jsonb) - '" + RateGuardPauseExtraKey + "')"
}

// HasRateGuardPause reports whether a decoded accounts.extra map carries an
// active upstream rate-guard pause marker.
func HasRateGuardPause(extra map[string]any) bool {
	if extra == nil {
		return false
	}
	_, ok := extra[RateGuardPauseExtraKey].(map[string]any)
	return ok
}
