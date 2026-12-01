package store

import (
	"context"
	"database/sql"

	"lumen/internal/core"
)

// PreviewCollection returns the first three items for a cover, or up to five
// items from the newest day for an open preview. Both follow grid order.
func (s *Store) PreviewCollection(ctx context.Context, view core.View, minScore float64, newestDayOnly bool) ([]core.CollectionPreviewItem, error) {
	if view.Filter == core.FilterTrash {
		return nil, ErrInvalidFilter
	}
	where, args, err := s.viewSQL(ctx, view, minScore)
	if err != nil {
		return nil, err
	}
	limit := 3
	if newestDayOnly {
		limit = 5
	}
	items, err := queryAll(ctx, s.r, func(r *sql.Rows) (item core.CollectionPreviewItem, err error) {
		err = r.Scan(append([]any{&item.ID, &item.Day}, gridFields(&item.GridItem)...)...)
		return item, err
	}, "SELECT id, "+calendarDaySQL+", "+gridColumns+" FROM assets WHERE "+where+
		" ORDER BY "+viewOrder(view)+" LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	if newestDayOnly && len(items) > 1 {
		for i, item := range items[1:] {
			if item.Day != items[0].Day {
				return items[:i+1], nil
			}
		}
	}
	return items, nil
}
