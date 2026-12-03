package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"lumen/internal/core"
)

// ErrSelectionChanged refuses a snapshot whose membership may have changed.
var ErrSelectionChanged = errors.New("the selection changed; select the results again")

// Selection resolves stable visible IDs and their membership revision.
func (s *Store) Selection(ctx context.Context, view core.View, ids []int64, search bool) (core.Selection, error) {
	return s.resolveSelection(ctx, view, ids, search, nil, nil)
}

// SelectionRange resolves the inclusive range between two visible timeline assets.
func (s *Store) SelectionRange(ctx context.Context, view core.View, from, to int64) (core.Selection, error) {
	return s.resolveSelection(ctx, view, nil, false, nil, &[2]int64{from, to})
}

// SelectionDay resolves only the IDs from one calendar day of the view.
func (s *Store) SelectionDay(ctx context.Context, view core.View, day string) (core.Selection, error) {
	when, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return core.Selection{}, err
	}
	bounds := s.dayBounds(view, when, when)
	return s.resolveSelection(ctx, view, nil, false, &bounds, nil)
}

func (s *Store) resolveSelection(ctx context.Context, view core.View, ids []int64, search bool, day *dayBoundaries, endpoints *[2]int64) (core.Selection, error) {
	var before int64
	if err := s.r.QueryRowContext(ctx, selectionRevisionSQL).Scan(&before); err != nil {
		return core.Selection{}, err
	}
	confidence, err := s.Float(ctx, core.SettingTagConfidence, core.TagConfidenceDefault)
	if err != nil {
		return core.Selection{}, err
	}
	where, args, err := s.viewSQL(ctx, view, confidence)
	if err != nil {
		return core.Selection{}, err
	}
	order := viewOrder(view)
	if day != nil {
		where += " AND " + day.sql
		args = append(args, day.start, day.end)
	}
	if search {
		data, err := json.Marshal(ids)
		if err != nil {
			return core.Selection{}, err
		}
		// Ranked results keep the order they were given in.
		where, args = visible+" AND id IN (SELECT value FROM json_each(?1))", []any{string(data)}
		order = "(SELECT key FROM json_each(?1) WHERE value = assets.id)"
	}
	var sel core.Selection
	err = s.read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, selectionRevisionSQL).Scan(&sel.Revision); err != nil {
			return err
		}
		// View planning reads album/event rules before this transaction. Reject
		// changes spanning those reads instead of binding old rules to a new revision.
		if sel.Revision != before {
			return ErrSelectionChanged
		}
		var err error
		if endpoints != nil {
			sel.IDs, err = rangeIDs(ctx, tx, viewDateColumn(view), order, where, args, *endpoints)
			return err
		}
		sel.IDs, err = queryAll(ctx, tx, scanID, "SELECT id FROM assets WHERE "+where+" ORDER BY "+order, args...)
		return err
	})
	return sel, err
}

func rangeIDs(ctx context.Context, tx *sql.Tx, date, order, where string, args []any, endpoints [2]int64) ([]int64, error) {
	type endpoint struct{ date, id int64 }
	bounds, err := queryAll(ctx, tx, func(r *sql.Rows) (p endpoint, err error) {
		err = r.Scan(&p.date, &p.id)
		return p, err
	}, "SELECT "+date+", id FROM assets WHERE "+where+" AND id IN (?, ?) ORDER BY "+order,
		append(args, endpoints[0], endpoints[1])...)
	if err != nil || len(bounds) == 0 {
		return nil, err
	}
	if endpoints[0] == endpoints[1] {
		return []int64{endpoints[0]}, nil
	}
	if len(bounds) != 2 {
		return nil, nil
	}
	start, end := bounds[1], bounds[0]
	key := "(" + date + ", id)"
	return queryAll(ctx, tx, scanID,
		"SELECT id FROM assets WHERE "+where+" AND "+key+" >= (?, ?) AND "+key+" <= (?, ?) ORDER BY "+order,
		append(args, start.date, start.id, end.date, end.id)...)
}

// ValidateSelection rejects stale query selections before batch admission.
func (s *Store) ValidateSelection(ctx context.Context, sel core.Selection) error {
	var revision int64
	if err := s.r.QueryRowContext(ctx, selectionRevisionSQL).Scan(&revision); err != nil {
		return err
	}
	if revision != sel.Revision {
		return ErrSelectionChanged
	}
	return nil
}

const selectionRevisionSQL = "SELECT (SELECT value FROM selection_revision WHERE id = 1) + visible_value FROM event_revision WHERE id = 1"
