package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"lumen/internal/core"
)

func TestCollectionMediaFiltersAgreeOnDaysItemsAndSelection(t *testing.T) {
	st, ctx := placedLibrary(t)
	check(t, errOf(st.w.ExecContext(ctx, `UPDATE assets SET kind = 'video' WHERE id IN (2, 3, 6)`)))
	for _, id := range []int64{1, 3, 5, 6} {
		check(t, st.SetFavourite(ctx, id, true))
	}
	manual, err := st.CreateAlbum(ctx, "Mixed", core.AlbumManual, core.AlbumRule{}, []int64{1, 2, 3, 5})
	check(t, err)
	smart, err := st.CreateAlbum(ctx, "Favourite videos", core.AlbumSmart, core.AlbumRule{Kind: core.KindVideo, Favourites: true}, nil)
	check(t, err)
	_, err = st.SetBlock(ctx, core.BlockPlace, 2, "", core.BlockLabel)
	check(t, err)

	for _, tc := range []struct {
		name  string
		view  core.View
		ids   []int64
		days  []core.DayBucket
		place string
	}{
		{"manual photos", core.View{Album: manual, Kind: core.KindPhoto}, []int64{1, 5}, []core.DayBucket{{Day: "2026-10-03", Count: 1}, {Day: "2026-10-02", Count: 1}}, "Paris"},
		{"manual videos", core.View{Album: manual, Kind: core.KindVideo}, []int64{2, 3}, []core.DayBucket{{Day: "2026-10-03", Count: 2}}, ""},
		{"smart videos", core.View{Album: smart, Kind: core.KindVideo}, []int64{3, 6}, []core.DayBucket{{Day: "2026-10-03", Count: 1}, {Day: "2026-10-02", Count: 1}}, ""},
		{"smart rule conflict", core.View{Album: smart, Kind: core.KindPhoto}, nil, nil, ""},
		{"favourite photos", core.View{Filter: core.FilterFavourites, Kind: core.KindPhoto}, []int64{1, 5}, []core.DayBucket{{Day: "2026-10-03", Count: 1}, {Day: "2026-10-02", Count: 1}}, "Paris"},
		{"favourite videos", core.View{Filter: core.FilterFavourites, Kind: core.KindVideo}, []int64{3, 6}, []core.DayBucket{{Day: "2026-10-03", Count: 1}, {Day: "2026-10-02", Count: 1}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buckets, err := st.DayBuckets(ctx, tc.view, core.TagConfidenceDefault)
			check(t, err)
			if !slices.Equal(buckets, tc.days) {
				t.Fatalf("day buckets = %v, want %v", buckets, tc.days)
			}
			days, err := st.DayItems(ctx, "2026-10-02", "2026-10-03", tc.view, core.TagConfidenceDefault)
			check(t, err)
			var ids []int64
			for _, day := range days {
				for _, it := range day.Items {
					ids = append(ids, it.ID)
				}
			}
			if !slices.Equal(ids, tc.ids) || (len(days) > 0 && days[0].Place != tc.place) {
				t.Fatalf("day items = %+v, want IDs %v and first place %q", days, tc.ids, tc.place)
			}
			selection, err := st.Selection(ctx, tc.view, nil, false)
			check(t, err)
			if !slices.Equal(selection.IDs, tc.ids) {
				t.Fatalf("selection = %v, want %v", selection.IDs, tc.ids)
			}
		})
	}
	view := core.View{Album: manual, Kind: core.KindVideo}
	_, err = st.SetBlock(ctx, core.BlockAlbum, manual, "", core.BlockLabel)
	check(t, err)
	if _, err := st.Selection(ctx, view, nil, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("blocked album selection: %v", err)
	}
}

func TestManualAlbumsKeepAssetIdentityAndRespectVisibility(t *testing.T) {
	st, ctx := openTest(t), context.Background()
	src, err := st.AddSource(ctx, `C:\Photos`)
	check(t, err)
	check(t, errOf(st.Ingest(ctx, []IngestItem{item(src.ID, `C:\Photos\one.jpg`, "one")})))
	var asset, file int64
	check(t, st.r.QueryRowContext(ctx, `SELECT id FROM assets`).Scan(&asset))
	check(t, st.r.QueryRowContext(ctx, `SELECT id FROM files`).Scan(&file))
	id, err := st.CreateAlbum(ctx, " Weekend ", core.AlbumManual, core.AlbumRule{}, nil)
	check(t, err)
	check(t, st.SetAlbumItem(ctx, asset, id, true))
	check(t, st.SetAlbumItem(ctx, asset, id, true)) // idempotent
	if ids, err := st.AssetAlbums(ctx, asset); err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("membership = %v, %v", ids, err)
	}
	view := core.View{Album: id}
	if buckets, err := st.DayBuckets(ctx, view, 0.02); err != nil || len(buckets) != 1 || buckets[0].Count != 1 {
		t.Fatalf("album timeline = %+v, %v", buckets, err)
	}
	// No cover until the photo has a thumbnail to show.
	if albums, err := st.Albums(ctx, 0.02); err != nil || len(albums) != 1 || albums[0].Name != "Weekend" || albums[0].Count != 1 || albums[0].Cover != 0 {
		t.Fatalf("albums = %+v, %v", albums, err)
	}
	check(t, st.SaveThumbnails(ctx, "t", []ThumbResult{{AssetID: asset}}))
	if albums, err := st.Albums(ctx, 0.02); err != nil || albums[0].Cover != asset || albums[0].CoverThumb == 0 {
		t.Fatalf("albums with a thumbnail = %+v, %v", albums, err)
	}
	check(t, st.RemoveFiles(ctx, []int64{file}))
	if albums, err := st.Albums(ctx, 0.02); err != nil || albums[0].Count != 0 {
		t.Fatalf("missing asset still shown: %+v, %v", albums, err)
	}
	check(t, errOf(st.Ingest(ctx, []IngestItem{item(src.ID, `C:\Photos\moved.jpg`, "one")})))
	if albums, err := st.Albums(ctx, 0.02); err != nil || albums[0].Count != 1 {
		t.Fatalf("moved asset lost membership: %+v, %v", albums, err)
	}
	check(t, st.DeleteAlbum(ctx, id))
	if ids, err := st.AssetAlbums(ctx, asset); err != nil || len(ids) != 0 {
		t.Fatalf("membership after delete = %v, %v", ids, err)
	}
	if _, err := st.DayBuckets(ctx, view, 0.02); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted album view: %v", err)
	}
}

func TestAlbumListKeepsLiveCountsAndNewestVisibleThumbnail(t *testing.T) {
	st, ctx := placedLibrary(t)
	check(t, errOf(st.w.ExecContext(ctx, `UPDATE assets SET
		taken_at = CASE WHEN id = 1 THEN -1 WHEN id IN (2, 3) THEN -2 ELSE -3 END,
		thumb_version = CASE WHEN id BETWEEN 2 AND 5 THEN id ELSE 0 END,
		favourite = id BETWEEN 1 AND 4,
		missing_since = CASE WHEN id = 4 THEN 1 END,
		hidden = id = 5, trashed_at = CASE WHEN id = 6 THEN 1 END`)))

	first, err := st.CreateAlbum(ctx, "Album 2", core.AlbumManual, core.AlbumRule{}, []int64{1, 2, 3})
	check(t, err)
	second, err := st.CreateAlbum(ctx, "Album 10", core.AlbumManual, core.AlbumRule{}, []int64{1, 2})
	check(t, err)
	empty, err := st.CreateAlbum(ctx, "Empty", core.AlbumManual, core.AlbumRule{}, nil)
	check(t, err)
	rule := core.AlbumRule{Favourites: true}
	smart1, err := st.CreateAlbum(ctx, "Smart 1", core.AlbumSmart, rule, nil)
	check(t, err)
	smart2, err := st.CreateAlbum(ctx, "Smart 2", core.AlbumSmart, rule, nil)
	check(t, err)
	check(t, errOf(st.w.ExecContext(ctx, `INSERT INTO album_items (album_id, asset_id, added_at)
		VALUES (?, 4, 0), (?, 5, 0), (?, 6, 0)`, first, first, first)))

	type summary struct {
		id    int64
		count int
		cover int64
		thumb int
	}
	assertList := func(want ...summary) {
		t.Helper()
		albums, err := st.Albums(ctx, core.TagConfidenceDefault)
		check(t, err)
		var got []summary
		for _, a := range albums {
			got = append(got, summary{a.ID, a.Count, a.Cover, a.CoverThumb})
		}
		if !slices.Equal(got, want) {
			t.Fatalf("album summaries = %+v, want %+v", got, want)
		}
	}
	assertList(summary{first, 3, 3, 3}, summary{second, 2, 2, 2}, summary{id: empty},
		summary{smart1, 3, 3, 3}, summary{smart2, 3, 3, 3})

	// A date edit changes the cover with no change in membership. Thumbnail
	// revisions also propagate independently of the count and cover identity.
	check(t, st.SetTakenAt(ctx, []int64{2}, 0))
	check(t, errOf(st.w.ExecContext(ctx, `UPDATE assets SET thumb_version = 9 WHERE id = 2`)))
	assertList(summary{first, 3, 2, 9}, summary{second, 2, 2, 9}, summary{id: empty},
		summary{smart1, 3, 2, 9}, summary{smart2, 3, 2, 9})

	_, err = st.SetBlock(ctx, core.BlockAlbum, second, "", core.BlockLabel)
	check(t, err)
	_, err = st.SetBlock(ctx, core.BlockAsset, 2, "", core.BlockPhotos)
	check(t, err)
	assertList(summary{first, 2, 3, 3}, summary{id: empty}, summary{smart1, 2, 3, 3}, summary{smart2, 2, 3, 3})

	_, err = st.SetBlock(ctx, core.BlockPlace, 2, "", core.BlockPhotos)
	check(t, err)
	assertList(summary{first, 1, 0, 0}, summary{id: empty}, summary{smart1, 1, 0, 0}, summary{smart2, 1, 0, 0})
}

func TestSmartAlbumReevaluatesCurrentMetadataAndTags(t *testing.T) {
	st, ctx := openTest(t), context.Background()
	src, err := st.AddSource(ctx, `C:\Photos`)
	check(t, err)
	photo := item(src.ID, `C:\Photos\a.jpg`, "photo")
	photo.TakenAt = time.Date(2025, 3, 14, 12, 0, 0, 0, time.UTC).Unix()
	video := item(src.ID, `C:\Photos\clip.mp4`, "video")
	video.Kind, video.TakenAt = core.KindVideo, photo.TakenAt
	check(t, errOf(st.Ingest(ctx, []IngestItem{photo, video})))
	var id int64
	check(t, st.r.QueryRowContext(ctx, `SELECT id FROM assets WHERE kind = 'photo'`).Scan(&id))
	tag, err := st.CreateTag(ctx, "Trip", core.TagManual, nil)
	check(t, err)
	rule := core.AlbumRule{Kind: core.KindPhoto, Favourites: true, From: "2025-03-14", To: "2025-03-14", Tag: tag}
	album, err := st.CreateAlbum(ctx, "Trip favourites", core.AlbumSmart, rule, nil)
	check(t, err)
	assertCount := func(want int) {
		t.Helper()
		albums, err := st.Albums(ctx, 0.3)
		if err != nil || len(albums) != 1 || albums[0].Count != want {
			t.Fatalf("albums = %+v, %v; want count %d", albums, err, want)
		}
		buckets, err := st.DayBuckets(ctx, core.View{Album: album}, 0.3)
		if err != nil || len(buckets) != want {
			t.Fatalf("timeline = %+v, %v; want %d", buckets, err, want)
		}
		if want > 0 {
			items, err := st.DayItems(ctx, "2025-03-14", "2025-03-14", core.View{Album: album}, 0.3)
			if err != nil || len(items) != 1 || len(items[0].Items) != 1 || items[0].Items[0].ID != id {
				t.Fatalf("day items = %+v, %v", items, err)
			}
		}
	}
	assertCount(0)
	check(t, st.SetFavourite(ctx, id, true))
	check(t, st.TagAsset(ctx, id, tag))
	assertCount(1)
	check(t, st.UntagAsset(ctx, id, tag))
	assertCount(0)
	check(t, st.UpdateAlbum(ctx, album, "All March", core.AlbumRule{From: "2025-03-01", To: "2025-03-31"}))
	albums, err := st.Albums(ctx, 0.02)
	if err != nil || albums[0].Name != "All March" || albums[0].Count != 2 {
		t.Fatalf("updated rule = %+v, %v", albums, err)
	}
}

func TestAlbumValidation(t *testing.T) {
	st, ctx := openTest(t), context.Background()
	if _, err := st.CreateAlbum(ctx, " ", core.AlbumManual, core.AlbumRule{}, nil); !errors.Is(err, ErrInvalidAlbum) {
		t.Fatalf("blank name: %v", err)
	}
	if _, err := st.CreateAlbum(ctx, "Bad dates", core.AlbumSmart, core.AlbumRule{From: "2025-02-30"}, nil); !errors.Is(err, ErrInvalidAlbum) {
		t.Fatalf("invalid date: %v", err)
	}
	if _, err := st.CreateAlbum(ctx, "Backwards", core.AlbumSmart, core.AlbumRule{From: "2025-04-01", To: "2025-03-01"}, nil); !errors.Is(err, ErrInvalidAlbum) {
		t.Fatalf("backwards dates: %v", err)
	}
	id, err := st.CreateAlbum(ctx, "Holiday", core.AlbumManual, core.AlbumRule{}, nil)
	check(t, err)
	if _, err := st.CreateAlbum(ctx, "holiday", core.AlbumSmart, core.AlbumRule{}, nil); !errors.Is(err, ErrAlbumExists) {
		t.Fatalf("duplicate name: %v", err)
	}
	if err := st.SetAlbumItem(ctx, 999, id, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing asset: %v", err)
	}
	if err := st.UpdateAlbum(ctx, 999, "missing", core.AlbumRule{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing album: %v", err)
	}
}

func TestSmartAlbumFollowsPersonCorrections(t *testing.T) {
	st, ctx, a, b, _ := peopleFixture(t)
	fa, fb := facesOf(t, st, a)[0].ID, facesOf(t, st, b)[0].ID
	person, err := st.NameFaces(ctx, []int64{fa, fb}, "Ali")
	check(t, err)
	album, err := st.CreateAlbum(ctx, "Ali", core.AlbumSmart, core.AlbumRule{Person: person}, nil)
	check(t, err)
	if albums, err := st.Albums(ctx, 0.02); err != nil || albums[0].Count != 2 {
		t.Fatalf("person album = %+v, %v", albums, err)
	}
	check(t, st.RejectFaces(ctx, person, []int64{fb}))
	if albums, err := st.Albums(ctx, 0.02); err != nil || albums[0].Count != 1 || albums[0].ID != album {
		t.Fatalf("after correction = %+v, %v", albums, err)
	}
}

func TestSmartAlbumFollowsMergedPerson(t *testing.T) {
	st, ctx, a, b, _ := peopleFixture(t)
	from, err := st.NameFaces(ctx, []int64{facesOf(t, st, a)[0].ID}, "First")
	check(t, err)
	into, err := st.NameFaces(ctx, []int64{facesOf(t, st, b)[0].ID}, "Second")
	check(t, err)
	id, err := st.CreateAlbum(ctx, "Family", core.AlbumSmart, core.AlbumRule{Person: from}, nil)
	check(t, err)
	check(t, st.MergePeople(ctx, from, into, core.MergeKeepAsk))
	albums, err := st.Albums(ctx, 0.02)
	check(t, err)
	if len(albums) != 1 || albums[0].Rule.Person != into || albums[0].Count != 2 {
		t.Fatalf("merged album = %+v", albums)
	}
	buckets, err := st.DayBuckets(ctx, core.View{Album: id}, 0.02)
	check(t, err)
	if len(buckets) != 1 || buckets[0].Count != 2 {
		t.Fatalf("merged timeline = %+v", buckets)
	}
}

func TestSmartAlbumRetainsEmptyUnnamedPerson(t *testing.T) {
	st, ctx, a, _, _ := peopleFixture(t)
	face := facesOf(t, st, a)[0].ID
	person, err := st.NameFaces(ctx, []int64{face}, "")
	check(t, err)
	_, err = st.CreateAlbum(ctx, "Someone", core.AlbumSmart, core.AlbumRule{Person: person}, nil)
	check(t, err)
	// Moving its last face away normally removes an unnamed person.
	_, err = st.NameFaces(ctx, []int64{face}, "Another person")
	check(t, err)
	p, err := st.Person(ctx, person)
	check(t, err)
	if p.Count != 0 {
		t.Fatalf("empty person = %+v", p)
	}
}

func TestSmartAlbumProtectsTagReference(t *testing.T) {
	st, ctx := openTest(t), context.Background()
	tag, err := st.CreateTag(ctx, "Trip", core.TagManual, nil)
	check(t, err)
	id, err := st.CreateAlbum(ctx, "Trips", core.AlbumSmart, core.AlbumRule{Tag: tag}, nil)
	check(t, err)
	if err := st.DeleteTag(ctx, tag); !errors.Is(err, ErrTagInAlbum) {
		t.Fatalf("deleting referenced tag: %v", err)
	}
	check(t, st.UpdateAlbum(ctx, id, "Trips", core.AlbumRule{}))
	check(t, st.DeleteTag(ctx, tag))
	for _, rule := range []core.AlbumRule{{Tag: tag}, {Person: 999}} {
		if _, err := st.CreateAlbum(ctx, "Invalid", core.AlbumSmart, rule, nil); !errors.Is(err, ErrInvalidAlbum) {
			t.Fatalf("creating dangling rule %+v: %v", rule, err)
		}
		if err := st.UpdateAlbum(ctx, id, "Invalid", rule); !errors.Is(err, ErrInvalidAlbum) {
			t.Fatalf("updating dangling rule %+v: %v", rule, err)
		}
	}
}

func TestVocabularyRetainsTagUsedBySmartAlbum(t *testing.T) {
	st, ctx := openTest(t), context.Background()
	check(t, st.SyncVocabulary(ctx, []VocabLabel{{Name: "Old Thing", Prompts: []string{"old"}}}))
	tag, _, err := st.TagByName(ctx, "Old Thing")
	check(t, err)
	_, err = st.CreateAlbum(ctx, "Saved", core.AlbumSmart, core.AlbumRule{Tag: tag}, nil)
	check(t, err)
	check(t, st.SyncVocabulary(ctx, []VocabLabel{{Name: "New Thing", Prompts: []string{"new"}}}))
	got, kind, err := st.TagByName(ctx, "Old Thing")
	check(t, err)
	if got != tag || kind != core.TagManual {
		t.Fatalf("retired tag = %d, %s", got, kind)
	}
}
