package sweeper

import "context"

// ResetRetryableFailures moves failed records that never produced a broadcast
// transaction back to planned so the next manual run retries them. Records
// with a sweep or gas hash are deliberately excluded: a second signature could
// pay twice, and only an explicit on-chain check may decide those.
//
// Rows parked for a permanent business reason (below the per-address minimum,
// chain/token no longer configured) are not retried either.
func (e *Executor) ResetRetryableFailures(ctx context.Context, limit int) (int, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := e.queries().QueryContext(ctx, `
		UPDATE sweep_records s SET status='planned', error='', revision=0, updated_at=NOW()
		WHERE s.id IN (
			SELECT f.id FROM sweep_records f
			WHERE f.status='failed'
			  AND COALESCE(f.sweep_tx_hash,'')=''
			  AND COALESCE(f.gas_tx_hash,'')=''
			  AND COALESCE(f.error,'') NOT ILIKE '%per-address sweep minimum%'
			  AND COALESCE(f.error,'') NOT LIKE 'stale pending released:%'
			  AND COALESCE(f.error,'') NOT LIKE 'swept rollback released:%'
			  -- A live row for the same chain/address/token already owns the
			  -- partial unique index; resetting a duplicate would abort the whole
			  -- UPDATE and make every click fail with a generic payment error.
			  AND NOT EXISTS (
				SELECT 1 FROM sweep_records a
				WHERE a.chain=f.chain
				  AND ((a.chain <> 'solana' AND lower(a.from_address)=lower(f.from_address) AND lower(a.token)=lower(f.token))
				       OR (a.chain = 'solana' AND a.from_address=f.from_address AND a.token=f.token))
				  AND a.status NOT IN ('swept','failed')
			  )
			ORDER BY f.updated_at ASC
			LIMIT $1
		)
		RETURNING s.id`, limit)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}
