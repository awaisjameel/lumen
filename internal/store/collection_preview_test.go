package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"lumen/internal/core"
)

func TestCollectionPreviewMatchesTheVisibleGrid(t *testing.T) {
	st, tag, _ := previewLibrary(t)
	ctx := t.Context()
	manual, err := st.CreateAlbum(ctx, "Manual", core.AlbumManual, core.AlbumRule{}, []int64{3, 4, 10, 12, 16, 20})
	check(t, err)
	smart, err := st.CreateAlbum(ctx, "Smart", core.AlbumSmart, core.AlbumRule{Tag: tag}, nil)
	check(t, err)
	for _, tc := range []struct {
		name string
		view core.View
	}{
		{"all media", core.View{}},
		{"favourites", core.View{Filter: core.FilterFavourites}},
		{"thing", core.View{Tag: tag}},
		{"person", core.View{Person: 1}},
		{"manual album", core.View{Album: manual}},
		{"photo filter on a smart album", core.View{Album: smart, Kind: core.KindPhoto}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			days, err := st.DayItems(ctx, "2025-03-14", "2025-03-17", tc.view, 0.3)
			check(t, err)
			if len(days) == 0 {
				t.Fatal("the reference grid is empty")
			}
			want := make([]core.CollectionPreviewItem, 0)
			for _, day := range days {
				for _, item := range day.Items {
					want = append(want, core.CollectionPreviewItem{GridItem: item, Day: day.Day})
				}
			}
			cover, err := st.PreviewCollection(ctx, tc.view, 0.3, false)
			check(t, err)
			if !slices.Equal(cover, want[:min(3, len(want))]) {
				t.Fatalf("cover = %+v, grid = %+v", cover, want)
			}
			preview, err := st.PreviewCollection(ctx, tc.view, 0.3, true)
			check(t, err)
			if !slices.Equal(preview, want[:min(5, len(days[0].Items))]) {
				t.Fatalf("newest-day preview = %+v, grid = %+v", preview, want)
			}
		})
	}
}

func TestCollectionPreviewsTrackDateCorrectionsAndBlocks(t *testing.T) {
	st, ctx := placedLibrary(t)
	view := core.View{Place: 2}
	readIDs := func(newestDayOnly bool) []int64 {
		t.Helper()
		items, err := st.PreviewCollection(ctx, view, 0.3, newestDayOnly)
		check(t, err)
		ids := make([]int64, len(items))
		for i, item := range items {
			ids[i] = item.ID
		}
		return ids
	}
	if got := readIDs(false); !slices.Equal(got, []int64{2, 3, 6}) {
		t.Fatalf("mosaic must fill across days: %v", got)
	}
	if got := readIDs(true); !slices.Equal(got, []int64{2, 3}) {
		t.Fatalf("preview must stop at the newest day: %v", got)
	}
	check(t, st.SetTakenAt(ctx, []int64{6}, time.Date(2026, 10, 3, 12, 0, 20, 0, time.UTC).Unix()))
	if got := readIDs(true); !slices.Equal(got, []int64{6, 2, 3}) {
		t.Fatalf("date correction and equal-time ID tie = %v", got)
	}
	_, err := st.SetBlock(ctx, core.BlockAsset, 6, "", core.BlockPhotos)
	check(t, err)
	if got := readIDs(true); !slices.Equal(got, []int64{2, 3}) {
		t.Fatalf("covered photo included: %v", got)
	}
	_, err = st.SetBlock(ctx, core.BlockPlace, 2, "", core.BlockLabel)
	check(t, err)
	if _, err := st.PreviewCollection(ctx, view, 0.3, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("blocked place preview = %v", err)
	}
}

func TestCollectionPreviewBoundsADenseDayAndHonoursCancellation(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	_, err := st.w.ExecContext(ctx, `WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x < 1000)
		INSERT INTO assets(id, content_hash, kind, ext, taken_at, added_at, width, height, thumb_version)
		SELECT x, printf('%016x', x), 'photo', '.jpg', 1704067200, 0, 400, 300, 1 FROM n`)
	check(t, err)
	previews, err := st.PreviewCollection(ctx, core.View{}, 0.3, true)
	check(t, err)
	body, err := json.Marshal(previews)
	check(t, err)
	if len(previews) != 5 || len(body) > 512 || previews[0].ID != 1000 || previews[4].ID != 996 {
		t.Fatalf("dense day preview = %+v, body length %d", previews, len(body))
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := st.PreviewCollection(cancelled, core.View{}, 0.3, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled preview = %v", err)
	}
}
