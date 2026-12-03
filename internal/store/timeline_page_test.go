package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"lumen/internal/core"
)

func TestTimelinePagesPreserveTheWholeDayOrderVisibilityAndPlace(t *testing.T) {
	st, ctx := placedLibrary(t)
	const day = "2026-10-03"
	noon, err := time.Parse(time.DateTime, day+" 12:00:00")
	check(t, err)
	// Equal timestamps make the ID tie-break cross page boundaries.
	_, err = st.w.ExecContext(ctx, `WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x < ?)
		INSERT INTO assets(content_hash, kind, ext, taken_at, added_at, width, height, favourite, place_id)
		SELECT printf('timeline-%d', x), 'photo', '.jpg', ?, 0, 300, 200, 1, CASE WHEN x % 2 = 0 THEN 1 ELSE 2 END FROM n`,
		2*core.DayPageSize+2, noon.Unix())
	check(t, err)
	view := core.View{Filter: core.FilterFavourites, Kind: core.KindPhoto}
	whole, err := st.DayItems(ctx, day, day, view, 0)
	check(t, err)
	want := whole[0]
	if want.Place != "Paris" {
		t.Fatalf("the newest item should break the place tie, got %q", want.Place)
	}
	var ids []int64
	for start := 0; start < len(want.Items); start += core.DayPageSize {
		page, err := st.TimelinePage(ctx, day, view, 0, start, 0)
		check(t, err)
		end := min(len(want.Items), start+core.DayPageSize)
		if page.Start != start || !slices.Equal(page.Items, want.Items[start:end]) {
			t.Fatalf("page at %d has start %d and %d items, want exact items [%d,%d)", start, page.Start, len(page.Items), start, end)
		}
		if start == 0 && page.Place != want.Place {
			t.Fatalf("first page place = %q, want %q", page.Place, want.Place)
		}
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
	}
	sel, err := st.SelectionDay(ctx, view, day)
	check(t, err)
	if !slices.Equal(sel.IDs, ids) {
		t.Fatalf("a day selection must follow the grid order: got %d IDs, want %d", len(sel.IDs), len(ids))
	}
	anchor := ids[core.DayPageSize]
	_, err = st.SetBlock(ctx, core.BlockAsset, ids[0], "", core.BlockPhotos)
	check(t, err)
	_, err = st.SetBlock(ctx, core.BlockPlace, 2, "", core.BlockLabel)
	check(t, err)
	if err := st.ValidateSelection(ctx, sel); !errors.Is(err, ErrSelectionChanged) {
		t.Fatalf("pre-block day selection remained valid: %v", err)
	}
	page, err := st.TimelinePage(ctx, day, view, 0, 0, anchor)
	check(t, err)
	if page.Start != 0 || page.Place != "" || len(page.Items) != core.DayPageSize || page.Items[core.DayPageSize-1].ID != anchor {
		t.Fatalf("anchor should move to the last item on the first page after the block: start=%d len=%d place=%q",
			page.Start, len(page.Items), page.Place)
	}
	blocked, err := st.TimelinePage(ctx, day, view, 0, 0, ids[0])
	check(t, err)
	if blocked.Start != -1 || len(blocked.Items) != 0 {
		t.Fatalf("blocked anchor was admitted: %+v", blocked)
	}
	if _, err := st.TimelinePage(ctx, day, view, 0, 1, 0); !errors.Is(err, ErrInvalidFilter) {
		t.Fatalf("misaligned offset returned %v", err)
	}
	if _, err := st.SelectionDay(ctx, view, ""); err == nil {
		t.Fatal("an empty day must not select the entire view")
	}
}

func TestTrashTimelinePagesShareLocalCalendarBoundsAndFileCaptions(t *testing.T) {
	st, ctx := placedLibrary(t)
	st.zone = time.FixedZone("test zone", 5*60*60)
	day := "2026-10-03"
	midnight := time.Date(2026, 10, 3, 0, 0, 0, 0, st.zone).Unix()
	_, err := st.w.ExecContext(ctx, `UPDATE assets SET trashed_at = CASE id
		WHEN 1 THEN ? - 1 WHEN 2 THEN ? WHEN 3 THEN ? + 1 ELSE ? + 86400 END`,
		midnight, midnight, midnight, midnight)
	check(t, err)
	view := core.View{Filter: core.FilterTrash}
	whole, err := st.DayItems(ctx, day, day, view, 0)
	check(t, err)
	page, err := st.TimelinePage(ctx, day, view, 0, 0, 2)
	check(t, err)
	sel, err := st.SelectionDay(ctx, view, day)
	check(t, err)
	if len(whole) != 1 || !slices.Equal(page.Items, whole[0].Items) ||
		!slices.Equal(sel.IDs, []int64{3, 2}) || page.Items[0].Name != "2.jpg" {
		t.Fatalf("local day or file captions disagree: whole=%+v, page=%+v, ids=%v", whole, page, sel.IDs)
	}
}
