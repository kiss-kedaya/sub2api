package repository

import "github.com/Wei-Shaw/sub2api/internal/accounttimer"

// accountManualOffSQL guards every automatic schedulable=TRUE writer in this
// package: an operator-owned pause (accounts.extra.schedulable_manual_off) is
// only lifted by explicit administrator intent.
const accountManualOffSQL = accounttimer.ManualOffSQL

// accountRateGuardPauseSQL guards every automatic schedulable=TRUE writer in
// this package: an active upstream rate-guard pause is only lifted when the
// rate guard sees the upstream rate return within threshold or an administrator
// explicitly resumes scheduling.
const accountRateGuardPauseSQL = accounttimer.RateGuardPauseSQL
