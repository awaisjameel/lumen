package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"lumen/internal/core"
)

// SelectedFiles reads one primary file per visible asset, without loading
// the full library or deriving event names for explicit destinations.
func (s *Store) SelectedFiles(ctx context.Context, ids []int64) (OrganiseSnapshot, error) {
	var snap OrganiseSnapshot
	data, err := json.Marshal(ids)
	if err != nil {
		return snap, err
	}
	err = s.read(ctx, func(tx *sql.Tx) error {
		var err error
		snap.Files, err = queryAll(ctx, tx, func(r *sql.Rows) (f OrganiseFile, err error) {
			err = r.Scan(&f.FileID, &f.AssetID, &f.SourceID, &f.Root, &f.Path, &f.Size, &f.MTime)
			return f, err
		}, `SELECT f.id, f.asset_id, f.source_id, s.path, f.path, f.size, f.mtime
			FROM files f JOIN assets a ON a.id = f.asset_id JOIN sources s ON s.id = f.source_id
			WHERE a.id IN (SELECT value FROM json_each(?)) AND s.enabled = 1 AND `+visibleA+`
			AND f.id = (SELECT min(f2.id) FROM files f2 JOIN sources s2 ON s2.id = f2.source_id WHERE f2.asset_id = a.id AND s2.enabled = 1)
			ORDER BY a.id`, string(data))
		if err != nil {
			return err
		}
		snap.BlockedDirs, err = blockedFolders(ctx, tx)
		return err
	})
	return snap, err
}

// KnownDestinations checks candidate paths against the canonical folded
// index, including indexed files that happen to be absent from disk.
func (s *Store) KnownDestinations(ctx context.Context, paths []string) (map[string]bool, error) {
	values, err := json.Marshal(paths)
	if err != nil {
		return nil, err
	}
	matches, err := queryAll(ctx, s.r, func(r *sql.Rows) (path string, err error) {
		err = r.Scan(&path)
		return path, err
	}, "SELECT candidate.value FROM json_each(?) candidate WHERE EXISTS (SELECT 1 FROM files WHERE "+knownDestination("candidate.value")+")", string(values))
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(matches))
	for _, path := range matches {
		known[core.Fold(path)] = true
	}
	return known, nil
}

// KnownDestination checks one name without building and decoding a list.
func (s *Store) KnownDestination(ctx context.Context, path string) (bool, error) {
	var known bool
	err := s.r.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM files WHERE "+knownDestination("?1")+")", path).Scan(&known)
	return known, err
}

func knownDestination(candidate string) string {
	return foldPath + " = " + foldKey(candidate)
}
