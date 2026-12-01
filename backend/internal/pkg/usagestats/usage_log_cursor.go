package usagestats

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

const (
	// usage_logs.model / requested_model are VARCHAR(100) (characters, not bytes).
	// Multi-byte UTF-8 (up to 400 bytes) + JSON escaping (\u00xx) + base64 expansion
	// can exceed 512 bytes, so keep generous yet DoS-safe bounds.
	maxUsageLogCursorEncodedLen = 1280
	maxUsageLogCursorModelLen   = 512
)

// ErrInvalidUsageLogCursor indicates a malformed or mismatched keyset cursor.
var ErrInvalidUsageLogCursor = errors.New("invalid usage log cursor")

// UsageLogCursor encodes an opaque keyset pagination position and snapshot upper bound
// (MaxID) for stable multi-page usage exports without OFFSET drift or COUNT(*) caching.
// A cursor is strictly a position, never an authorization token: callers must always
// retain authenticated user/team/API-key scope predicates alongside it.
type UsageLogCursor struct {
	SortBy    string     `json:"sb"`
	SortOrder string     `json:"so"`
	ID        int64      `json:"id"`
	CreatedAt *time.Time `json:"t,omitempty"`
	Model     *string    `json:"m,omitempty"`
	MaxID     int64      `json:"mx"`
}

// EncodeUsageLogCursor encodes a cursor to an opaque URL-safe string.
func EncodeUsageLogCursor(cursor UsageLogCursor) string {
	normalized := UsageLogCursor{
		SortBy:    strings.ToLower(strings.TrimSpace(cursor.SortBy)),
		SortOrder: strings.ToLower(strings.TrimSpace(cursor.SortOrder)),
		ID:        cursor.ID,
		MaxID:     cursor.MaxID,
	}
	if cursor.CreatedAt != nil {
		t := cursor.CreatedAt.UTC()
		normalized.CreatedAt = &t
	}
	if cursor.Model != nil {
		m := *cursor.Model
		normalized.Model = &m
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// ParseUsageLogCursor decodes and validates a cursor against the request's normalized
// sort column and direction.
func ParseUsageLogCursor(value, expectedSortBy, expectedSortOrder string) (*UsageLogCursor, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxUsageLogCursorEncodedLen {
		return nil, ErrInvalidUsageLogCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidUsageLogCursor
	}

	var cursor UsageLogCursor
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cursor); err != nil {
		return nil, ErrInvalidUsageLogCursor
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, ErrInvalidUsageLogCursor
	}

	expectedSortBy = strings.ToLower(strings.TrimSpace(expectedSortBy))
	expectedSortOrder = strings.ToLower(strings.TrimSpace(expectedSortOrder))
	if cursor.SortBy != expectedSortBy || cursor.SortOrder != expectedSortOrder {
		return nil, ErrInvalidUsageLogCursor
	}
	if cursor.SortOrder != "asc" && cursor.SortOrder != "desc" {
		return nil, ErrInvalidUsageLogCursor
	}
	if cursor.ID <= 0 || cursor.MaxID < cursor.ID {
		return nil, ErrInvalidUsageLogCursor
	}

	switch cursor.SortBy {
	case "created_at":
		if cursor.CreatedAt == nil || cursor.CreatedAt.IsZero() || cursor.Model != nil {
			return nil, ErrInvalidUsageLogCursor
		}
		t := cursor.CreatedAt.UTC()
		cursor.CreatedAt = &t
	case "model":
		if cursor.Model == nil || len(*cursor.Model) > maxUsageLogCursorModelLen || cursor.CreatedAt != nil {
			return nil, ErrInvalidUsageLogCursor
		}
	case "id":
		if cursor.CreatedAt != nil || cursor.Model != nil {
			return nil, ErrInvalidUsageLogCursor
		}
	default:
		return nil, ErrInvalidUsageLogCursor
	}

	return &cursor, nil
}
