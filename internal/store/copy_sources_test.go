package store

import (
	"errors"
	"slices"
	"testing"

	"lumen/internal/core"
)

func TestCopySourcesKeepFallbackOrderAndRefreshVisibilityBetweenPages(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	src, err := st.AddSource(ctx, `C:\Photos`)
	check(t, err)
	primary, fallback := `C:\Photos\z.jpg`, `C:\Photos\a.jpg`
	check(t, errOf(st.Ingest(ctx, []IngestItem{
		item(src.ID, primary, "same"),
		item(src.ID, fallback, "same"),
		item(src.ID, `C:\Photos\other.jpg`, "other"),
	})))
	const destination = `C:\Photos\privé\export.jpg`
	_, err = st.SetBlock(ctx, core.BlockFolder, 0, `C:\Photos\PRIVÉ`, core.BlockPhotos)
	check(t, err)
	ids := make([]int64, copySourcePageSize+1)
	for i := range ids {
		ids[i] = 1
	}
	ids[len(ids)-1] = 2
	count := 0
	for file, err := range st.CopySources(ctx, ids) {
		if count == copySourcePageSize {
			if !errors.Is(err, ErrNotFound) || len(file.Paths) != 0 {
				t.Fatalf("covered asset in the next page: %+v, %v", file, err)
			}
			count++
			continue
		}
		check(t, err)
		if !slices.Equal(file.Paths, []string{primary, fallback}) || file.Kind != core.KindPhoto {
			t.Fatalf("copy order or metadata changed: %+v", file)
		}
		if !errors.Is(file.CheckDestination(destination), ErrNotFound) {
			t.Fatal("the preview allowed a covered destination")
		}
		check(t, file.CheckDestination(`C:\Photos\privé-public\export.jpg`))
		if count == 0 {
			check(t, st.TrashAssets(ctx, []int64{2}))
		}
		count++
	}
	if count != len(ids) {
		t.Fatalf("read %d of %d requested rows", count, len(ids))
	}
}
