package admin

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

var (
	// ErrUsageRequestIDEmpty indicates an empty normalized request_id search term.
	ErrUsageRequestIDEmpty = errors.New("request_id must not be empty")
	// ErrUsageRequestIDRangeWide indicates a short fuzzy request_id search over >24h.
	ErrUsageRequestIDRangeWide = errors.New("short request_id searches require a date range within 24 hours or exact =id")
)

// ParseUsageDateBoundary keeps date-only clients compatible and accepts local
// second-precision timestamps in the user's timezone. SQL uses [start, end),
// so an explicitly selected end second includes that entire second.
func ParseUsageDateBoundary(value, userTZ string, end bool) (time.Time, error) {
	value = strings.TrimSpace(value)
	if len(value) == len("2006-01-02") {
		t, err := timezone.ParseInUserLocation("2006-01-02", value, userTZ)
		if err == nil && end {
			t = t.AddDate(0, 0, 1)
		}
		return t, err
	}
	var parsed time.Time
	var err error
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		parsed, err = timezone.ParseInUserLocation(layout, value, userTZ)
		if err == nil {
			if parsed.Nanosecond() != 0 {
				return time.Time{}, fmt.Errorf("time precision must not exceed seconds")
			}
			if end {
				parsed = parsed.Add(time.Second)
			}
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date/time, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss: %w", err)
}

func parseUsageDateBoundary(value, userTZ string, end bool) (time.Time, error) {
	return ParseUsageDateBoundary(value, userTZ, end)
}

// ValidateUsageRequestIDSearch rejects short unanchored LIKE patterns without a
// bounded 24h date window so request_id searches cannot trigger wide scans.
func ValidateUsageRequestIDSearch(input string, start, end *time.Time) error {
	if input == "" {
		return nil
	}
	exact := strings.HasPrefix(input, "=")
	if exact || strings.HasPrefix(input, "^") {
		input = strings.TrimSpace(input[1:])
	}
	normalized := service.NormalizeUsageRequestIDKey(input)
	if normalized == "" {
		return ErrUsageRequestIDEmpty
	}
	if exact {
		return nil
	}
	run := 0
	for _, r := range normalized {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			run++
		} else {
			run = 0
		}
		if run >= 3 {
			return nil
		}
	}
	if start == nil || end == nil || end.Sub(*start) > 24*time.Hour+time.Second {
		return ErrUsageRequestIDRangeWide
	}
	return nil
}
