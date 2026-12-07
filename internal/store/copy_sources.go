package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"iter"
	"slices"

	"lumen/internal/core"
)

const copySourcePageSize = 128

// CopySource holds the visible asset and its copies in their normal fallback
// order, along with the destination policy from the same planning snapshot.
type CopySource struct {
	AssetID  int64
	Paths    []string
	Kind     core.Kind
	Duration int64
	blocked  []string
}

// CheckDestination checks the preview's snapshot. Publication revalidates
// against the current library through ExportAllowed.
func (f CopySource) CheckDestination(path string) error {
	return checkCopyDestination(path, f.blocked)
}

// CopySources reads the requested assets in bounded pages and yields them in
// input order, including repeat assets used to select different copies. Each
// page releases its read transaction before the planner inspects the disk.
func (s *Store) CopySources(ctx context.Context, ids []int64) iter.Seq2[CopySource, error] {
	return func(yield func(CopySource, error) bool) {
		for page := range slices.Chunk(ids, copySourcePageSize) {
			files, err := s.copySources(ctx, page)
			if err != nil {
				yield(CopySource{}, err)
				return
			}
			for _, id := range page {
				file, ok := files[id]
				if !ok {
					yield(CopySource{}, ErrNotFound)
					return
				}
				if !yield(file, nil) {
					return
				}
			}
		}
	}
}

func (s *Store) copySources(ctx context.Context, ids []int64) (map[int64]CopySource, error) {
	input, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	files := make(map[int64]CopySource, len(ids))
	err = s.read(ctx, func(tx *sql.Tx) error {
		blocked, err := blockedFolders(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT a.id, a.kind, COALESCE(a.duration_ms, 0), f.path
			FROM assets a JOIN files f ON f.asset_id = a.id
			WHERE a.id IN (SELECT value FROM json_each(?)) AND `+visibleA+`
			ORDER BY a.id, f.id`, string(input))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var kind core.Kind
			var duration int64
			var path string
			if err := rows.Scan(&id, &kind, &duration, &path); err != nil {
				return err
			}
			source := files[id]
			source.Paths = append(source.Paths, path)
			source.AssetID, source.Kind, source.Duration, source.blocked = id, kind, duration, blocked
			files[id] = source
		}
		return rows.Err()
	})
	return files, err
}

func checkCopyDestination(path string, blocked []string) error {
	if slices.ContainsFunc(blocked, func(dir string) bool { return core.IsWithin(path, dir) }) {
		return ErrNotFound
	}
	return nil
}
