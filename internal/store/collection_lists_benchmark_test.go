package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"lumen/internal/core"
)

// BenchmarkCollectionLists profiles dense GPS data and overlapping album
// memberships independently of the general library latency gate.
func BenchmarkCollectionLists(b *testing.B) {
	ctx := b.Context()
	st, err := Open(filepath.Join(b.TempDir(), "library.db"))
	mustBench(b, err)
	b.Cleanup(func() { mustBench(b, st.Close()) })
	mustBench(b, st.tx(ctx, func(tx *sql.Tx) error {
		for _, statement := range []string{
			`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<200)
			INSERT INTO places (id, name, region, country, lat, lon)
			SELECT n, 'City '||n, '', 'Fixture', n/10.0, n/10.0 FROM seq`,
			`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<100000)
			INSERT INTO assets (id, content_hash, kind, ext, taken_at, added_at, place_id, lat, lon, favourite, thumb_version)
			SELECT n, printf('%016x', n), CASE WHEN n%10=0 THEN 'video' ELSE 'photo' END,
				CASE WHEN n%10=0 THEN '.mp4' ELSE '.jpg' END,
				1764547200 + n%3600, 0, 1+(n/2000+n%5)%200, 21.0, 90.0, n%3=0, n%7
			FROM seq`,
			`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<240)
			INSERT INTO albums (id, name, kind, rule_json, created_at)
			SELECT n, 'Album '||n, CASE WHEN n<=200 THEN 'manual' ELSE 'smart' END,
				CASE WHEN n<=200 THEN '{}' ELSE json_object('kind',
					CASE n%4 WHEN 0 THEN 'video' WHEN 1 THEN 'photo' ELSE '' END,
					'favourites', json(CASE WHEN n%2=0 THEN 'true' ELSE 'false' END)) END, 0
			FROM seq`,
			`WITH offsets(n) AS (VALUES(0),(1),(2))
			INSERT INTO album_items (album_id, asset_id, added_at)
			SELECT 1+((id/2+n*37)%195), id, 0 FROM assets CROSS JOIN offsets`,
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	}))
	_, err = st.SetBlock(ctx, core.BlockPlace, 1, "", core.BlockPhotos)
	mustBench(b, err)
	_, err = st.SetBlock(ctx, core.BlockAlbum, 2, "", core.BlockLabel)
	mustBench(b, err)
	_, err = st.w.ExecContext(ctx, "PRAGMA optimize = 0x10002")
	mustBench(b, err)

	profileAlbums := func(name string, size int) {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				albums, err := st.Albums(ctx, core.TagConfidenceDefault)
				mustBench(b, err)
				if len(albums) != size {
					b.Fatalf("got %d albums, want %d", len(albums), size)
				}
			}
		})
	}
	profileAlbums("OverlappingRules", 239)
	_, err = st.w.ExecContext(ctx, `UPDATE albums SET rule_json = json_set(rule_json, '$.from',
		date('2025-12-01', printf('-%d days', id-200))) WHERE kind = 'smart'`)
	mustBench(b, err)
	profileAlbums("DistinctRules", 239)
	_, err = st.w.ExecContext(ctx, "DELETE FROM albums WHERE id > 200")
	mustBench(b, err)
	profileAlbums("ManualOnly", 199)
	b.Run("Places", func(b *testing.B) {
		for b.Loop() {
			places, err := st.Places(ctx)
			mustBench(b, err)
			if len(places) != 53 {
				b.Fatalf("got %d places, want 53", len(places))
			}
		}
	})
}
