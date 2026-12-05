package repository

import "github.com/Wei-Shaw/sub2api/internal/accounttimer"

// accountManualOffSQL guards every automatic schedulable=TRUE writer in this
// package: an operator-owned pause (accounts.extra.schedulable_manual_off) is
// only lifted by explicit administrator intent.
const accountManualOffSQL = accounttimer.ManualOffSQL
