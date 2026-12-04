package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"lumen/internal/core"
)

func unrankedFaceIDs(ctx context.Context, inputs []FaceRankInput) ([]int64, error) {
	ids := make([]int64, len(inputs))
	for i, input := range inputs {
		ids[i] = input.ID
	}
	return ids, ctx.Err()
}

func TestFaceReviewPagesRetainRankAndRecheckVisibility(t *testing.T) {
	st, ctx, a, b, c := peopleFixture(t)
	faceA := facesOf(t, st, a)[0].ID
	faceB := facesOf(t, st, b)[0].ID
	faceC := facesOf(t, st, c)[0].ID
	person, err := st.NameFaces(ctx, []int64{faceA, faceB, faceC}, "Ali")
	check(t, err)
	rankCalls := 0
	reader := NewFaceReviewReader(st, func(ctx context.Context, inputs []FaceRankInput) ([]int64, error) {
		rankCalls++
		ids, err := unrankedFaceIDs(ctx, inputs)
		slices.Sort(ids)
		slices.Reverse(ids)
		return ids, err
	})

	first, err := reader.Read(ctx, person, 1)
	check(t, err)
	if first.Person.ID != person || !slices.Equal(first.IDs, []int64{faceC, faceB, faceA}) ||
		len(first.Faces) != 1 || first.Faces[0].ID != faceC {
		t.Fatalf("first page = %+v", first)
	}
	first.IDs[0] = -1
	warm, err := reader.Read(ctx, person, 1)
	check(t, err)
	if rankCalls != 1 || !slices.Equal(warm.IDs, []int64{faceC, faceB, faceA}) {
		t.Fatalf("warm ranking = %v after %d rank calls", warm.IDs, rankCalls)
	}
	warm.IDs[0] = -1
	warm, err = reader.Read(ctx, person, 1)
	check(t, err)
	if rankCalls != 1 || warm.IDs[0] != faceC {
		t.Fatalf("second warm ranking = %v after %d rank calls", warm.IDs, rankCalls)
	}
	page, err := st.PersonFacePage(ctx, person, first.Revision, []int64{faceB, faceA})
	check(t, err)
	if page.Stale || len(page.Faces) != 2 || page.Faces[0].ID != faceB || page.Faces[1].ID != faceA {
		t.Fatalf("next page = %+v", page)
	}

	_, _, err = st.SetFaceBlock(ctx, faceB, core.BlockLabel, false, false)
	check(t, err)
	page, err = st.PersonFacePage(ctx, person, first.Revision, []int64{faceB, faceA})
	check(t, err)
	if !page.Stale || len(page.Faces) != 0 {
		t.Fatalf("former page after blocking = %+v", page)
	}
	current, err := reader.Read(ctx, person, 1)
	check(t, err)
	if rankCalls != 2 || !slices.Equal(current.IDs, []int64{faceC, faceA}) {
		t.Fatalf("current ranking = %v after %d rank calls", current.IDs, rankCalls)
	}
	page, err = st.PersonFacePage(ctx, person, current.Revision, []int64{faceB, faceA})
	check(t, err)
	if !page.Stale || len(page.Faces) != 0 {
		t.Fatalf("request for a covered face in the current revision = %+v", page)
	}

	check(t, st.RejectFaces(ctx, person, []int64{faceA}))
	page, err = st.PersonFacePage(ctx, person, current.Revision, []int64{faceA})
	check(t, err)
	if !page.Stale || len(page.Faces) != 0 {
		t.Fatalf("former page after correction = %+v", page)
	}
}

func TestFaceReviewReaderReordersTiesAfterADateCorrectionAndRefusesABlockedPerson(t *testing.T) {
	st, ctx, a, b, _ := peopleFixture(t)
	first := facesOf(t, st, a)[0].ID
	second := facesOf(t, st, b)[0].ID
	person, err := st.NameFaces(ctx, []int64{first, second}, "Review")
	check(t, err)

	check(t, st.SetTakenAt(ctx, []int64{a}, 1_800_000_000))
	reader := NewFaceReviewReader(st, unrankedFaceIDs)
	before, err := reader.Read(ctx, person, 1)
	check(t, err)
	if !slices.Equal(before.IDs, []int64{first, second}) {
		t.Fatalf("original order = %v", before.IDs)
	}

	check(t, st.SetTakenAt(ctx, []int64{b}, 1_800_000_001))
	after, err := reader.Read(ctx, person, 1)
	check(t, err)
	if after.Revision == before.Revision || !slices.Equal(after.IDs, []int64{second, first}) {
		t.Fatalf("corrected review = %+v", after)
	}

	_, err = st.SetBlock(ctx, core.BlockPerson, person, "", core.BlockLabel)
	check(t, err)
	blocked, err := reader.Read(ctx, person, 1)
	if !errors.Is(err, ErrNotFound) || len(blocked.IDs) != 0 || len(blocked.Faces) != 0 {
		t.Fatalf("blocked review = %+v, %v", blocked, err)
	}
}

func TestFaceReviewReaderKeepsOnlyOneBoundedRankingFromTheNewestRevision(t *testing.T) {
	reader := &FaceReviewReader{}
	reader.remember(9, 4, []int64{3, 1})
	reader.remember(8, 3, []int64{2, 4})
	reader.remember(8, 5, make([]int64, faceReviewCacheLimit+1))
	if got := reader.cached(9, 4); !slices.Equal(got, []int64{3, 1}) {
		t.Fatalf("recent ranking = %v", got)
	}
	if reader.cached(8, 3) != nil || reader.cached(8, 5) != nil {
		t.Fatal("retained an older or oversized ranking")
	}
	reader.remember(8, 5, []int64{2, 4})
	if reader.cached(9, 4) != nil || !slices.Equal(reader.cached(8, 5), []int64{2, 4}) {
		t.Fatal("the latest ranking did not replace the previous one")
	}
}
