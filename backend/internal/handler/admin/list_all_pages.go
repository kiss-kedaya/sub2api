package admin

import (
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

type listAllPagesLimitError struct {
	Total int64
	Limit int
}

func (e *listAllPagesLimitError) Error() string {
	return fmt.Sprintf("list matches %d rows; limit is %d", e.Total, e.Limit)
}

// listAllPages reads every page of an offset-paginated list.
// Rows are de-duplicated by ID because a row inserted between two reads shifts
// the following page and would otherwise be returned twice.
func listAllPages[T any](fetch func(page, pageSize int) ([]T, int64, error), id func(T) int64) ([]T, error) {
	return listPagesUpTo(fetch, id, 0)
}

// listPagesUpTo reads pages of an offset-paginated list up to maxRows (when > 0).
// When maxRows > 0, both the repository-reported total and the accumulated
// deduplicated row count are checked before returning on a short page so
// callers preserve memory limits even if a batch has fewer than MaxPageSize rows.
func listPagesUpTo[T any](fetch func(page, pageSize int) ([]T, int64, error), id func(T) int64, maxRows int) ([]T, error) {
	var all []T
	seen := make(map[int64]struct{})
	for page := 1; ; page++ {
		batch, total, err := fetch(page, pagination.MaxPageSize)
		if err != nil {
			return nil, err
		}
		if maxRows > 0 && total > int64(maxRows) {
			return nil, &listAllPagesLimitError{Total: total, Limit: maxRows}
		}
		for _, item := range batch {
			if _, ok := seen[id(item)]; ok {
				continue
			}
			seen[id(item)] = struct{}{}
			all = append(all, item)
			if maxRows > 0 && len(all) > maxRows {
				reportedTotal := total
				if int64(len(all)) > reportedTotal {
					reportedTotal = int64(len(all))
				}
				return nil, &listAllPagesLimitError{Total: reportedTotal, Limit: maxRows}
			}
		}
		if len(batch) < pagination.MaxPageSize {
			return all, nil
		}
	}
}
