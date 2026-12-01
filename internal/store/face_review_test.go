package store

import (
	"slices"
	"testing"

	"lumen/internal/core"
)

func unrankedFaceIDs(inputs []FaceRankInput) []int64 {
	ids := make([]int64, len(inputs))
	for i, input := range inputs {
		ids[i] = input.ID
	}
	return ids
}

func TestFaceReviewPagesRetainRankAndRecheckVisibility(t *testing.T) {
	st, ctx, a, b, c := peopleFixture(t)
	faceA := facesOf(t, st, a)[0].ID
	faceB := facesOf(t, st, b)[0].ID
	faceC := facesOf(t, st, c)[0].ID
	person, err := st.NameFaces(ctx, []int64{faceA, faceB, faceC}, "Ali")
	check(t, err)
	rank := func(inputs []FaceRankInput) []int64 {
		ids := unrankedFaceIDs(inputs)
		slices.Sort(ids)
		slices.Reverse(ids)
		return ids
	}

	first, err := st.PersonFaceReview(ctx, person, 1, rank)
	check(t, err)
	if first.Person.ID != person || !slices.Equal(first.IDs, []int64{faceC, faceB, faceA}) ||
		len(first.Faces) != 1 || first.Faces[0].ID != faceC {
		t.Fatalf("first page = %+v", first)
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
	current, err := st.PersonFaceReview(ctx, person, 1, rank)
	check(t, err)
	if !slices.Equal(current.IDs, []int64{faceC, faceA}) {
		t.Fatalf("current ranking = %v", current.IDs)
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
