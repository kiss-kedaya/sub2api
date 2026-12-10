package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	zeroOutputDiagQueueCap         = 2048
	zeroOutputDiagBatchMax         = 128
	zeroOutputDiagBatchWindow      = 25 * time.Millisecond
	zeroOutputDiagWriteTimeout     = 5 * time.Second
	zeroOutputDiagWriteAttempts    = 3
	zeroOutputDiagColumnCount      = 29
	zeroOutputDiagHeadersColIndex  = 11 // zero-based position of upstream_headers JSONB column
	zeroOutputDiagRawUsageColIndex = 28 // zero-based position of raw_usage_json JSONB column

	zeroOutputDiagRetentionDays = 3
	zeroOutputDiagPruneBatch    = 5000
	zeroOutputDiagPrunePasses   = 200

	zeroOutputDiagFallbackWindow = 5 * time.Minute
)

var zeroOutputDiagShutdownBudget = 3 * time.Second

func zeroOutputDiagPruneSQL() string {
	return `DELETE FROM usage_zero_output_diagnostics WHERE ctid IN (SELECT ctid FROM usage_zero_output_diagnostics WHERE created_at < NOW() - INTERVAL '` +
		strconv.Itoa(zeroOutputDiagRetentionDays) + ` days' LIMIT ` + strconv.Itoa(zeroOutputDiagPruneBatch) + `)`
}

// RecordZeroOutputDiagnostic enqueues a diagnostic row onto a bounded
// non-blocking async batch writer. It never blocks gateway billing or drops
// usage logs when the queue is full.
func (r *usageLogRepository) RecordZeroOutputDiagnostic(record service.UsageZeroOutputDiagnostic) {
	if r == nil || r.db == nil {
		return
	}
	r.startZeroOutputDiagWriter()
	select {
	case <-r.zeroOutputDiagDone:
		return
	default:
	}
	select {
	case r.zeroOutputDiagQueue <- record:
	default:
		if dropped, ok := r.zeroOutputDiagQueueDrops.add(1, time.Now()); ok {
			logger.LegacyPrintf("zero_output_diagnostics", "queue full; diagnostic dropped (%d since last report)", dropped)
		}
	}
}

func (r *usageLogRepository) startZeroOutputDiagWriter() {
	if r.db != nil {
		// Ensure the hourly diagnostic retention prune loop runs even in
		// processes that only emit zero-output diagnostics and never record
		// connection traces.
		r.startConnectionWriter()
	}
	r.zeroOutputDiagOnce.Do(func() {
		r.zeroOutputDiagQueue = make(chan service.UsageZeroOutputDiagnostic, zeroOutputDiagQueueCap)
		r.zeroOutputDiagDone = make(chan struct{})
		r.zeroOutputDiagExited = make(chan struct{})
		r.zeroOutputDiagStarted.Store(true)
		go r.runZeroOutputDiagWriter()
	})
}

func (r *usageLogRepository) stopZeroOutputDiagWriter() {
	if r == nil || !r.zeroOutputDiagStarted.Load() {
		return
	}
	r.zeroOutputDiagStop.Do(func() { close(r.zeroOutputDiagDone) })
	timer := time.NewTimer(zeroOutputDiagShutdownBudget + time.Second)
	defer timer.Stop()
	select {
	case <-r.zeroOutputDiagExited:
	case <-timer.C:
	}
}

func (r *usageLogRepository) runZeroOutputDiagWriter() {
	defer close(r.zeroOutputDiagExited)
	batch := make([]service.UsageZeroOutputDiagnostic, 0, zeroOutputDiagBatchMax)
	for {
		select {
		case <-r.zeroOutputDiagDone:
			r.drainZeroOutputDiagQueue(batch[:0])
			return
		default:
		}
		select {
		case <-r.zeroOutputDiagDone:
			continue
		case first := <-r.zeroOutputDiagQueue:
			batch = r.collectZeroOutputDiagBatch(append(batch[:0], first))
			r.flushZeroOutputDiagBatch(context.Background(), batch)
			clear(batch)
		}
	}
}

func (r *usageLogRepository) collectZeroOutputDiagBatch(batch []service.UsageZeroOutputDiagnostic) []service.UsageZeroOutputDiagnostic {
	timer := time.NewTimer(zeroOutputDiagBatchWindow)
	defer timer.Stop()
	for len(batch) < zeroOutputDiagBatchMax {
		select {
		case rec := <-r.zeroOutputDiagQueue:
			batch = append(batch, rec)
		case <-timer.C:
			return batch
		case <-r.zeroOutputDiagDone:
			return batch
		}
	}
	return batch
}

func (r *usageLogRepository) takeQueuedZeroOutputDiags(batch []service.UsageZeroOutputDiagnostic) []service.UsageZeroOutputDiagnostic {
	for len(batch) < zeroOutputDiagBatchMax {
		select {
		case rec := <-r.zeroOutputDiagQueue:
			batch = append(batch, rec)
		default:
			return batch
		}
	}
	return batch
}

func (r *usageLogRepository) drainZeroOutputDiagQueue(batch []service.UsageZeroOutputDiagnostic) {
	ctx, cancel := context.WithTimeout(context.Background(), zeroOutputDiagShutdownBudget)
	defer cancel()
	for {
		batch = r.takeQueuedZeroOutputDiags(batch)
		if len(batch) == 0 {
			return
		}
		r.flushZeroOutputDiagBatch(ctx, batch)
		clear(batch)
		batch = batch[:0]
	}
}

func (r *usageLogRepository) flushZeroOutputDiagBatch(ctx context.Context, batch []service.UsageZeroOutputDiagnostic) {
	args := make([]any, 0, len(batch)*zeroOutputDiagColumnCount)
	for i := range batch {
		args = appendZeroOutputDiagArgs(args, batch[i])
	}
	rows := len(args) / zeroOutputDiagColumnCount
	if rows == 0 {
		return
	}
	err := r.writeZeroOutputDiagRows(ctx, args)
	if err == nil {
		return
	}
	if rows == 1 || !connectionTraceDataError(err) {
		r.dropZeroOutputDiags(rows, err)
		return
	}
	// On SQLSTATE 22/23 data error, write one by one so a single malformed row
	// never causes the rest of the batch to be lost.
	for i := 0; i < rows; i++ {
		rowErr := r.writeZeroOutputDiagRows(ctx, args[i*zeroOutputDiagColumnCount:(i+1)*zeroOutputDiagColumnCount])
		if rowErr == nil {
			continue
		}
		if connectionTraceDataError(rowErr) {
			r.dropZeroOutputDiags(1, rowErr)
			continue
		}
		r.dropZeroOutputDiags(rows-i, rowErr)
		return
	}
}

func (r *usageLogRepository) dropZeroOutputDiags(n int, err error) {
	if dropped, ok := r.zeroOutputDiagWriteDrops.add(n, time.Now()); ok {
		logger.LegacyPrintf("zero_output_diagnostics", "diagnostic persistence failed; %d dropped since last report (%s)", dropped, connectionTraceFailureReason(err))
	}
}

func (r *usageLogRepository) writeZeroOutputDiagRows(parent context.Context, args []any) error {
	query := zeroOutputDiagInsertSQL(len(args) / zeroOutputDiagColumnCount)
	var err error
	for attempt := 0; attempt < zeroOutputDiagWriteAttempts; attempt++ {
		ctx, cancel := context.WithTimeout(parent, zeroOutputDiagWriteTimeout)
		err = execAsyncCommit(ctx, r.db, query, args...)
		cancel()
		if err == nil || connectionTraceDataError(err) || parent.Err() != nil {
			return err
		}
	}
	return err
}

func appendZeroOutputDiagArgs(args []any, v service.UsageZeroOutputDiagnostic) []any {
	createdAt := v.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	var headersArg any
	if len(v.UpstreamHeaders) > 0 && json.Valid(v.UpstreamHeaders) {
		cleaned := zerooutputdiag.SanitizePGText(string(v.UpstreamHeaders))
		if len(cleaned) > zerooutputdiag.MaxHeadersJSONBytes {
			cleaned = ""
		}
		if cleaned != "" && json.Valid([]byte(cleaned)) {
			headersArg = cleaned
		}
	}
	bodySnippet := zerooutputdiag.ScrubSensitiveTokens(v.UpstreamBodySnippet)
	if len(bodySnippet) > zerooutputdiag.MaxBodySnippetBytes {
		bodySnippet = zerooutputdiag.RedactTrailingPartialSecret(
			truncateZeroDiagCol(bodySnippet, zerooutputdiag.MaxBodySnippetBytes),
		)
		if len(bodySnippet) > zerooutputdiag.MaxBodySnippetBytes {
			bodySnippet = truncateZeroDiagCol(bodySnippet, zerooutputdiag.MaxBodySnippetBytes)
		}
		v.BodyTruncated = true
	}
	var rawUsageArg any
	if len(v.RawUsageJSON) > 0 && json.Valid(v.RawUsageJSON) {
		cleaned := zerooutputdiag.ScrubSensitiveTokens(string(v.RawUsageJSON))
		if len(cleaned) > 0 && len(cleaned) <= zerooutputdiag.MaxRawUsageJSONBytes && json.Valid([]byte(cleaned)) {
			rawUsageArg = cleaned
		}
	}
	var preWaiveCostArg any
	if v.PreWaiveCost > 0 {
		preWaiveCostArg = v.PreWaiveCost
	}
	return append(args,
		v.UsageLogID,
		truncateZeroDiagCol(v.RequestID, 128),
		truncateZeroDiagCol(v.ClientRequestID, 128),
		v.AccountID,
		v.GroupID,
		truncateZeroDiagCol(v.Model, 128),
		truncateZeroDiagCol(v.Platform, 64),
		truncateZeroDiagCol(v.Phase, 64),
		v.RequestWritten,
		v.UpstreamStatus,
		truncateZeroDiagCol(zerooutputdiag.ScrubSensitiveTokens(v.UpstreamRequestID), 128),
		headersArg,
		bodySnippet,
		v.BodyBytesTotal,
		v.BodyTruncated,
		v.SSEEventCount,
		truncateZeroDiagCol(v.LastSSEEventType, 128),
		v.ResponseBytes,
		v.DownstreamBytes,
		v.DurationMs,
		truncateZeroDiagCol(zerooutputdiag.ScrubSensitiveTokens(v.ErrorSummary), zerooutputdiag.MaxErrorSummaryBytes),
		createdAt,
		truncateZeroDiagCol(v.UpstreamProgress, 16),
		truncateZeroDiagCol(v.VendorFingerprint, 32),
		truncateZeroDiagCol(v.WaiveReason, 64),
		preWaiveCostArg,
		truncateZeroDiagCol(v.StopReason, 64),
		v.DeliveredContentBytes,
		rawUsageArg,
	)
}

func truncateZeroDiagCol(s string, maxBytes int) string {
	s = zerooutputdiag.SanitizePGText(strings.TrimSpace(s))
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && (s[n]&0xc0) == 0x80 {
		n--
	}
	return s[:n]
}

func zeroOutputDiagInsertSQL(rows int) string {
	buf := make([]byte, 0, 768+rows*zeroOutputDiagColumnCount*6)
	buf = append(buf, `INSERT INTO usage_zero_output_diagnostics
  (usage_log_id,request_id,client_request_id,account_id,group_id,model,platform,phase,request_written,upstream_status,upstream_request_id,upstream_headers,upstream_body_snippet,body_bytes_total,body_truncated,sse_event_count,last_sse_event_type,response_bytes,downstream_bytes,duration_ms,error_summary,created_at,upstream_progress,vendor_fingerprint,waive_reason,pre_waive_cost,stop_reason,delivered_content_bytes,raw_usage_json)
  VALUES `...)
	n := 0
	for row := 0; row < rows; row++ {
		if row > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, '(')
		for col := 0; col < zeroOutputDiagColumnCount; col++ {
			if col > 0 {
				buf = append(buf, ',')
			}
			n++
			buf = append(buf, '$')
			buf = strconv.AppendInt(buf, int64(n), 10)
			if col == zeroOutputDiagHeadersColIndex || col == zeroOutputDiagRawUsageColIndex {
				buf = append(buf, "::jsonb"...)
			}
		}
		buf = append(buf, ')')
	}
	return string(buf)
}

const zeroOutputDiagSelectColumns = `id, usage_log_id, request_id, client_request_id, account_id, group_id, model, platform, phase, request_written, upstream_status, upstream_request_id, upstream_headers, upstream_body_snippet, body_bytes_total, body_truncated, sse_event_count, last_sse_event_type, response_bytes, downstream_bytes, duration_ms, error_summary, created_at, COALESCE(upstream_progress, ''), COALESCE(vendor_fingerprint, ''), COALESCE(waive_reason, ''), COALESCE(pre_waive_cost, 0), COALESCE(stop_reason, ''), COALESCE(delivered_content_bytes, 0), raw_usage_json`

// GetZeroOutputDiagnosticByUsageLogID fetches the diagnostic row matching
// usage_log_id first; when absent (e.g. async batched usage_logs insert where
// usage_log_id was 0 at capture time), falls back to usage_logs.request_id and
// client_request_id within a created_at +/- 5 minute window.
func (r *usageLogRepository) GetZeroOutputDiagnosticByUsageLogID(ctx context.Context, usageLogID int64) (*service.UsageZeroOutputDiagnostic, error) {
	if r == nil || r.sql == nil || usageLogID <= 0 {
		return nil, nil
	}

	diag, err := r.queryZeroOutputDiag(ctx,
		`SELECT `+zeroOutputDiagSelectColumns+` FROM usage_zero_output_diagnostics WHERE usage_log_id = $1 AND created_at >= NOW() - ($2 * INTERVAL '1 day') ORDER BY id DESC LIMIT 1`,
		usageLogID, zeroOutputDiagRetentionDays,
	)
	if err == nil {
		return diag, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	// Fallback: resolve request_id / client_request_id / created_at / transport
	// mode from usage_logs. Multi-turn WebSocket rows share client_request_id
	// across turns, so they must never fall back to client_request_id.
	var requestID, clientRequestID string
	var createdAt time.Time
	var requestType int16
	var openAIWSMode bool
	rows, err := r.sql.QueryContext(ctx,
		`SELECT COALESCE(request_id, ''), COALESCE(client_request_id, ''), created_at, COALESCE(request_type, 0), COALESCE(openai_ws_mode, false) FROM usage_logs WHERE id = $1 LIMIT 1`,
		usageLogID,
	)
	if err != nil {
		return nil, err
	}
	foundUsage := false
	if rows.Next() {
		if scanErr := rows.Scan(&requestID, &clientRequestID, &createdAt, &requestType, &openAIWSMode); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		foundUsage = true
	}
	rowErr := rows.Err()
	_ = rows.Close()
	if rowErr != nil {
		return nil, rowErr
	}
	if !foundUsage {
		return nil, nil
	}

	winStart := createdAt.Add(-zeroOutputDiagFallbackWindow)
	winEnd := createdAt.Add(zeroOutputDiagFallbackWindow)
	requestID = strings.TrimSpace(requestID)
	clientRequestID = strings.TrimSpace(clientRequestID)
	isWebSocketTurn := openAIWSMode || service.RequestTypeFromInt16(requestType) == service.RequestTypeWSV2

	if requestID != "" {
		diag, err = r.queryZeroOutputDiag(ctx,
			`SELECT `+zeroOutputDiagSelectColumns+` FROM usage_zero_output_diagnostics WHERE request_id = $1 AND created_at >= $2 AND created_at <= $3 AND created_at >= NOW() - ($4 * INTERVAL '1 day') ORDER BY id DESC LIMIT 1`,
			requestID, winStart, winEnd, zeroOutputDiagRetentionDays,
		)
		if err == nil {
			return diag, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	if clientRequestID != "" && !isWebSocketTurn {
		diag, err = r.queryZeroOutputDiag(ctx,
			`SELECT `+zeroOutputDiagSelectColumns+` FROM usage_zero_output_diagnostics WHERE client_request_id = $1 AND created_at >= $2 AND created_at <= $3 AND created_at >= NOW() - ($4 * INTERVAL '1 day') ORDER BY id DESC LIMIT 1`,
			clientRequestID, winStart, winEnd, zeroOutputDiagRetentionDays,
		)
		if err == nil {
			return diag, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	return nil, nil
}

func (r *usageLogRepository) queryZeroOutputDiag(ctx context.Context, query string, args ...any) (*service.UsageZeroOutputDiagnostic, error) {
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	var d service.UsageZeroOutputDiagnostic
	var headersRaw []byte
	var rawUsageRaw []byte
	if err := rows.Scan(
		&d.ID, &d.UsageLogID, &d.RequestID, &d.ClientRequestID,
		&d.AccountID, &d.GroupID, &d.Model, &d.Platform, &d.Phase,
		&d.RequestWritten, &d.UpstreamStatus, &d.UpstreamRequestID,
		&headersRaw, &d.UpstreamBodySnippet, &d.BodyBytesTotal,
		&d.BodyTruncated, &d.SSEEventCount, &d.LastSSEEventType,
		&d.ResponseBytes, &d.DownstreamBytes, &d.DurationMs,
		&d.ErrorSummary, &d.CreatedAt,
		&d.UpstreamProgress, &d.VendorFingerprint, &d.WaiveReason,
		&d.PreWaiveCost, &d.StopReason, &d.DeliveredContentBytes, &rawUsageRaw,
	); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(headersRaw) > 0 && string(headersRaw) != "null" {
		d.UpstreamHeaders = json.RawMessage(headersRaw)
	}
	if len(rawUsageRaw) > 0 && string(rawUsageRaw) != "null" {
		d.RawUsageJSON = json.RawMessage(rawUsageRaw)
	}
	return &d, nil
}

// GetAccountZeroOutputProfileAggregates aggregates recent zero-output diagnostic
// rows for one account grouped by (upstream_progress, phase) with up to 3 unique
// copyable upstream_request_id samples per bucket and the latest detected vendor fingerprint.
func (r *usageLogRepository) GetAccountZeroOutputProfileAggregates(
	ctx context.Context,
	accountID int64,
	since time.Time,
) (*service.AccountZeroOutputProfileAggregate, error) {
	if r == nil || r.sql == nil || accountID <= 0 {
		return &service.AccountZeroOutputProfileAggregate{}, nil
	}
	const query = `
		SELECT
			COALESCE(NULLIF(upstream_progress, ''), 'none') AS progress,
			COALESCE(phase, '') AS phase,
			COUNT(*) AS cnt,
			COALESCE(SUM(COALESCE(pre_waive_cost, 0)), 0) AS total_pre_waive_cost,
			COALESCE(
				array_to_json((ARRAY_AGG(DISTINCT upstream_request_id)
					FILTER (WHERE upstream_request_id IS NOT NULL AND upstream_request_id <> ''))[1:3])::text,
				'[]'
			) AS sample_ids_json,
			COALESCE(
				(ARRAY_AGG(vendor_fingerprint ORDER BY created_at DESC)
					FILTER (WHERE vendor_fingerprint IS NOT NULL AND vendor_fingerprint <> ''))[1],
				''
			) AS latest_vendor_fp
		FROM usage_zero_output_diagnostics
		WHERE account_id = $1 AND created_at >= $2
		GROUP BY 1, 2
		ORDER BY cnt DESC, progress ASC, phase ASC
	`
	rows, err := r.sql.QueryContext(ctx, query, accountID, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := &service.AccountZeroOutputProfileAggregate{}
	for rows.Next() {
		var (
			progress          string
			phase             string
			count             int64
			totalPreWaiveCost float64
			sampleIDsJSON     string
			latestVendorFP    string
		)
		if err := rows.Scan(&progress, &phase, &count, &totalPreWaiveCost, &sampleIDsJSON, &latestVendorFP); err != nil {
			return nil, err
		}
		var sampleIDs []string
		if trimmed := strings.TrimSpace(sampleIDsJSON); trimmed != "" && trimmed != "null" {
			_ = json.Unmarshal([]byte(trimmed), &sampleIDs)
		}
		if sampleIDs == nil {
			sampleIDs = []string{}
		}
		if len(sampleIDs) > 3 {
			sampleIDs = sampleIDs[:3]
		}
		if out.DetectedVendorFingerprint == "" && strings.TrimSpace(latestVendorFP) != "" {
			out.DetectedVendorFingerprint = strings.TrimSpace(latestVendorFP)
		}
		out.Buckets = append(out.Buckets, service.AccountZeroOutputProfileBucket{
			Progress:                 progress,
			Phase:                    phase,
			Count:                    count,
			TotalPreWaiveCost:        totalPreWaiveCost,
			SampleUpstreamRequestIDs: sampleIDs,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
