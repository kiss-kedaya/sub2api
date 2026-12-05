package accounttimer

// ManualOffExtraKey marks an operator-owned scheduling pause on accounts.extra.
//
// It is written only by explicit administrator intent (the scheduling switch,
// bulk scheduling edits and administrator-created one-shot close timers) and is
// removed only by the matching explicit "open" intent. Every automatic recovery
// path (error recovery, quality/admission resume, group quality cleanup, CRS
// sync, scheduled tests, token refresh, ...) must leave schedulable=FALSE while
// the marker exists, so a manual "off" can never be flipped back on by itself.
const ManualOffExtraKey = "schedulable_manual_off"

// ManualOffSQL is a boolean SQL predicate over the unqualified accounts.extra
// column reporting whether the row carries an operator-owned pause.
const ManualOffSQL = "COALESCE(jsonb_typeof(extra->'" + ManualOffExtraKey + "')='object', FALSE)"

// ManualOffClearExpr removes the marker from an accounts.extra expression.
func ManualOffClearExpr(extraExpr string) string {
	return "(COALESCE(" + extraExpr + ", '{}'::jsonb) - '" + ManualOffExtraKey + "')"
}

// ManualOffStampExpr stamps the marker onto an accounts.extra expression.
// atExpr must evaluate to a timestamptz and actorExpr to a bigint (or NULL).
func ManualOffStampExpr(extraExpr, atExpr, actorExpr, source string) string {
	return "jsonb_set(COALESCE(" + extraExpr + ", '{}'::jsonb), '{" + ManualOffExtraKey + "}', " +
		"jsonb_build_object('at', (" + atExpr + ")::timestamptz, 'by', (" + actorExpr + ")::bigint, 'source', '" + source + "'))"
}

// HasManualOff reports whether a decoded accounts.extra map carries the marker.
func HasManualOff(extra map[string]any) bool {
	if extra == nil {
		return false
	}
	_, ok := extra[ManualOffExtraKey].(map[string]any)
	return ok
}
