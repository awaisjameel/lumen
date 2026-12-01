package services

import (
	"errors"
	"testing"

	"lumen/internal/core"
	"lumen/internal/store"
)

func TestCollectionPreviewIsEmptyWhenItsCardBecomesBlocked(t *testing.T) {
	l, tag := screenshotLibrary(t)
	ctx := t.Context()
	check(t, l.st.TagAsset(ctx, l.a, tag))
	svc := &LibraryService{store: l.st}
	view := core.View{Tag: tag}
	preview, err := svc.PreviewCollection(ctx, view, false)
	check(t, err)
	if len(preview) != 1 || preview[0].ID != l.a {
		t.Fatalf("visible preview = %+v", preview)
	}
	_, err = l.st.SetBlock(ctx, core.BlockTag, tag, "", core.BlockLabel)
	check(t, err)
	for _, newest := range []bool{false, true} {
		got, err := svc.PreviewCollection(ctx, view, newest)
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("blocked preview = %#v, %v", got, err)
		}
	}
	if _, err := svc.PreviewCollection(ctx, core.View{Filter: core.FilterTrash}, false); !errors.Is(err, store.ErrInvalidFilter) {
		t.Fatalf("invalid preview filter = %v", err)
	}
}
