package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"lumen/internal/core"
)

const coveragePageSize = 128

// BlockCoverage lists the photos the block blockID covers, for the Blocked
// screen's browser: the present, untrashed, unhidden assets its target
// matches, whatever its mode (a label-only block's photos are listed too,
// though the library still shows them), newest first. Each carries the other
// photo-mode blocks that cover it as well, so the browser can say what still
// hides it once this block is removed. The match is blockMatch, the SQL
// visibility uses. A block that does not exist fails with ErrNotFound.
func (s *Store) BlockCoverage(ctx context.Context, blockID int64) ([]core.CoveredItem, error) {
	var items []core.CoveredItem
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		items, _, err = readBlockCoverage(ctx, tx, blockID, nil, -1)
		return err
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

// BlockCoveragePage reads only one page and resolves overlaps for that page.
func (s *Store) BlockCoveragePage(ctx context.Context, blockID int64, after *core.CoverageCursor) (core.CoveragePage, error) {
	return s.blockCoveragePage(ctx, blockID, after, coveragePageSize)
}

func (s *Store) blockCoveragePage(ctx context.Context, blockID int64, after *core.CoverageCursor, limit int) (core.CoveragePage, error) {
	var page core.CoveragePage
	err := s.read(ctx, func(tx *sql.Tx) error {
		var revision int64
		if err := tx.QueryRowContext(ctx, selectionRevisionSQL).Scan(&revision); err != nil {
			return err
		}
		if after != nil && (after.BlockID != blockID || after.Revision != revision) {
			return ErrSelectionChanged
		}
		items, next, err := readBlockCoverage(ctx, tx, blockID, after, limit)
		if err != nil {
			return err
		}
		if next != nil {
			next.Revision = revision
		}
		page = core.CoveragePage{Items: items, Next: next}
		return nil
	})
	return page, err
}

func readBlockCoverage(ctx context.Context, tx *sql.Tx, blockID int64, after *core.CoverageCursor, limit int) ([]core.CoveredItem, *core.CoverageCursor, error) {
	var found bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM blocks WHERE id = ?)", blockID).Scan(&found); err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, ErrNotFound
	}
	match := "EXISTS (SELECT 1 FROM blocks target WHERE target.id = ? AND " + blockMatch("assets", "target") + ")"
	args := []any{blockID}
	seek := ""
	if after != nil {
		seek = " AND (taken_at, id) < (?, ?)"
		args = append(args, after.TakenAt, after.ID)
	}
	rowLimit := limit
	if limit > 0 {
		rowLimit++ // One extra row says whether a continuation is needed.
	}
	args = append(args, rowLimit)
	rows, err := tx.QueryContext(ctx, `SELECT id, taken_at, `+gridColumns+`
		FROM assets WHERE `+baseVisibleOf("")+` AND `+match+seek+`
		ORDER BY taken_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	items := []core.CoveredItem{}
	var lastAt int64
	var next *core.CoverageCursor
	for rows.Next() {
		if limit > 0 && len(items) == limit {
			next = &core.CoverageCursor{BlockID: blockID, TakenAt: lastAt, ID: items[len(items)-1].ID}
			break
		}
		it := core.CoveredItem{HiddenBy: []core.BlockRef{}}
		if err := rows.Scan(append([]any{&it.ID, &lastAt}, gridFields(&it.GridItem)...)...); err != nil {
			return nil, nil, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	if len(items) != 0 {
		if err := addHiddenBy(ctx, tx, blockID, items); err != nil {
			return nil, nil, err
		}
	}
	return items, next, nil
}

// addHiddenBy fills in the other photo-mode blocks that cover each of items,
// all in one query over the covered assets.
func addHiddenBy(ctx context.Context, tx *sql.Tx, blockID int64, items []core.CoveredItem) error {
	ids := make([]int64, len(items))
	at := make(map[int64]int, len(items))
	for i, it := range items {
		ids[i], at[it.ID] = it.ID, i
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	type overlap struct {
		asset int64
		by    core.BlockRef
	}
	overlaps, err := queryAll(ctx, tx, func(r *sql.Rows) (o overlap, err error) {
		err = r.Scan(&o.asset, &o.by.ID, &o.by.Name)
		return o, err
	}, `SELECT assets.id, other.id, `+blockName("other")+`
		FROM blocks other, assets
		WHERE other.mode = 'photos' AND other.id != ?1
		AND assets.id IN (SELECT value FROM json_each(?2)) AND `+blockMatch("assets", "other")+`
		ORDER BY other.created_at DESC, other.id DESC`, blockID, string(list))
	if err != nil {
		return err
	}
	for _, o := range overlaps {
		items[at[o.asset]].HiddenBy = append(items[at[o.asset]].HiddenBy, o.by)
	}
	return nil
}
