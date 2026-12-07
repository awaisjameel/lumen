package store

import (
	"fmt"
	"path/filepath"
	"testing"

	"lumen/internal/core"
)

// BenchmarkCopyPlanningReads compares the SQLite work independently of file
// checks, suffix reservations and journal writes in BenchmarkFileBatches.
func BenchmarkCopyPlanningReads(b *testing.B) {
	ctx := b.Context()
	st, err := Open(filepath.Join(b.TempDir(), "library.db"))
	mustBench(b, err)
	b.Cleanup(func() { mustBench(b, st.Close()) })
	source, err := st.AddSource(ctx, `C:\Photos`)
	mustBench(b, err)
	const size = 1024
	items := make([]IngestItem, size)
	ids := make([]int64, size)
	for i := range items {
		items[i] = item(source.ID, fmt.Sprintf(`C:\Photos\photo-%04d.jpg`, i), fmt.Sprint(i))
		ids[i] = int64(i + 1)
	}
	_, err = st.Ingest(ctx, items)
	mustBench(b, err)
	_, err = st.SetBlock(ctx, core.BlockFolder, 0, `C:\Photos\private`, core.BlockPhotos)
	mustBench(b, err)
	const dest = `C:\Exports\file.jpg`
	b.Run("per-asset", func(b *testing.B) {
		for b.Loop() {
			for i, id := range ids {
				file, err := st.AssetFile(ctx, id, false)
				mustBench(b, err)
				if len(file.Paths) != 1 || file.Paths[0] != items[i].Path {
					b.Fatalf("asset %d: %+v", id, file)
				}
				mustBench(b, st.ExportAllowed(ctx, id, dest))
			}
		}
	})
	b.Run("pages", func(b *testing.B) {
		for b.Loop() {
			read := 0
			for file, err := range st.CopySources(ctx, ids) {
				mustBench(b, err)
				if read >= len(ids) || file.AssetID != ids[read] || len(file.Paths) != 1 || file.Paths[0] != items[read].Path {
					b.Fatalf("row %d: %+v", read, file)
				}
				mustBench(b, file.CheckDestination(dest))
				read++
			}
			if read != len(ids) {
				b.Fatalf("read %d of %d requested assets", read, len(ids))
			}
		}
	})
}
