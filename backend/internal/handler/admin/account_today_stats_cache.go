package admin

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

var accountTodayStatsLoadSlots = make(chan struct{}, 8)
var accountTodayStatsBatchCache = newNamedSnapshotCacheWithLoadSlots("account-today-stats-batch", 30*time.Second, accountTodayStatsLoadSlots)

func buildAccountTodayStatsBatchCacheKey(accountIDs []int64) string {
	if len(accountIDs) == 0 {
		return "accounts_today_stats_empty"
	}
	sorted := slices.Clone(accountIDs)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	var b strings.Builder
	b.Grow(len(sorted) * 6)
	_, _ = b.WriteString("accounts_today_stats:")
	for i, id := range sorted {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		_, _ = b.WriteString(strconv.FormatInt(id, 10))
	}
	return b.String()
}
