package search

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"lumen/internal/ai"
	"lumen/internal/core"
	"lumen/internal/store"
)

func TestBrowsingStartupAndColdIndexingLeaveSearchVectorsOnDisk(t *testing.T) {
	fixture, photo, video := searchFixture(t)
	ctx := t.Context()
	if err := fixture.store.SetInt(ctx, core.SettingVocabulary, VocabularyVersion); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(fixture.store, fixture.model)
	t.Cleanup(e.Close)
	e.Start(ctx)
	if err := e.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	commit := func(rs ...store.EmbedResult) {
		t.Helper()
		if err := e.Commit(e.LabelsGeneration(), rs, func(batch []store.EmbedResult) error {
			return e.store.SaveEmbeddings(ctx, e.model.Version, "test", batch)
		}); err != nil {
			t.Fatal(err)
		}
	}
	photoVec := store.EmbedResult{AssetID: photo, Vec: []int8{100, 0}, Scale: 0.01}
	commit(photoVec)
	if e.vectors != nil {
		t.Fatal("ordinary startup or indexing loaded the search vectors")
	}
	e.queries["beach"] = []float32{1, 0}
	checkHits := func(want int, first, at int64) {
		t.Helper()
		hits, complete, err := e.Search(ctx, "beach", nil)
		if err != nil || !complete || len(hits) != want || hits[0].ID != first || hits[0].At != at {
			t.Fatalf("search = %+v, complete=%v, err=%v", hits, complete, err)
		}
	}
	checkHits(1, photo, 0)
	photoVec.Vec = []int8{85, 53}
	commit(photoVec, store.EmbedResult{AssetID: video, Vec: []int8{0, 100}, Scale: 0.01,
		Frames: []store.FrameEmbedding{{At: 1000, Vec: []int8{100, 0}, Scale: 0.01}},
	})
	checkHits(2, video, 1000)

	e.tagMu.Lock()
	e.vectorUsed = time.Now().Add(-vectorIdle)
	e.tagMu.Unlock()
	e.expireVectors()
	if e.vectors != nil || e.vectorTimer != nil {
		t.Fatal("idle search retained its index")
	}
	commit(store.EmbedResult{AssetID: video, Vec: []int8{0, 100}, Scale: 0.01,
		Frames: []store.FrameEmbedding{{At: 2000, Vec: []int8{100, 0}, Scale: 0.01}},
	})
	checkHits(2, video, 2000)
}

func TestFirstVectorReadAndConcurrentCommitShareOneCompleteSnapshot(t *testing.T) {
	e, photo, _ := searchFixture(t)
	ctx := t.Context()
	saving, finish := make(chan struct{}), make(chan struct{})
	saved := make(chan error, 1)
	go func() {
		rs := []store.EmbedResult{{AssetID: photo, Vec: []int8{100, 0}, Scale: 0.01}}
		saved <- e.Commit(e.LabelsGeneration(), rs, func(batch []store.EmbedResult) error {
			close(saving)
			<-finish
			return e.store.SaveEmbeddings(ctx, e.model.Version, "test", batch)
		})
	}()
	<-saving
	var readers sync.WaitGroup
	const n = 8
	results := make(chan *assetVectors, n)
	for range n {
		readers.Go(func() {
			v, err := e.useVectors(ctx)
			if err != nil {
				t.Error(err)
			}
			results <- v
		})
	}
	close(finish)
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	readers.Wait()
	close(results)
	for v := range results {
		if v == nil || v != e.vectors || v.photos.Len() != 1 {
			t.Fatalf("reader missed the committed vector or got a duplicate index: %p", v)
		}
	}
}

func TestCancelledOrClosedSearchCannotPopulateTheVectorCache(t *testing.T) {
	fixture, _, _ := searchFixture(t)
	e := NewEngine(fixture.store, ai.Model{Dim: 2, Version: "test"})
	t.Cleanup(e.Close)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.useVectors(ctx); !errors.Is(err, context.Canceled) || e.vectors != nil {
		t.Fatalf("cancelled load published a snapshot: %v", err)
	}
	if _, err := e.useVectors(t.Context()); err != nil || e.vectors == nil {
		t.Fatalf("first use could not retry: %v", err)
	}
	e.Close()
	if _, err := e.useVectors(t.Context()); !errors.Is(err, ErrClosed) || e.vectors != nil {
		t.Fatalf("closed engine kept or loaded a snapshot: %v", err)
	}
}

func TestReservationSizesEverySliceAndPreservesExistingVectors(t *testing.T) {
	x := NewIndex(768)
	x.Put(7, make([]int8, 768), 0.1)
	x.reserve(10000)
	if x.Len() != 1 || cap(x.ids) < 10000 || cap(x.scales) < 10000 || cap(x.vecs) < 10000*768 {
		t.Fatal("reservation did not size every slice while retaining its rows")
	}
	original := &x.vecs[0]
	q := make([]int8, 768)
	for id := int64(8); id < 10007; id++ {
		x.Put(id, q, 0.2)
	}
	if &x.vecs[0] != original || x.Len() != 10000 || x.pos[7] != 0 || x.scales[0] != 0.1 {
		t.Fatal("reserved vectors grew or lost an existing vector")
	}
	x.reserve(1)
	if x.Len() != 10000 {
		t.Fatal("smaller reservation lost vectors")
	}
}

func TestEngineSizesItsStoredVectorsBeforeLoading(t *testing.T) {
	e, _, _ := searchFixture(t)
	const n = 4096
	src, err := e.store.AddSource(t.Context(), `C:\Load`)
	if err != nil {
		t.Fatal(err)
	}
	items := make([]store.IngestItem, n)
	embeddings := make([]store.EmbedResult, n)
	for i := range items {
		items[i] = store.IngestItem{SourceID: src.ID, Path: fmt.Sprintf(`C:\Load\%d.jpg`, i), Hash: []byte(fmt.Sprintf("load-%d", i)), Kind: core.KindPhoto, TakenAt: 1}
		embeddings[i] = store.EmbedResult{AssetID: int64(i + 3), Vec: []int8{1, 2}, Scale: 0.1}
	}
	if _, err := e.store.Ingest(t.Context(), items); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SaveEmbeddings(t.Context(), e.model.Version, "v", embeddings); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetInt(t.Context(), core.SettingVocabulary, VocabularyVersion); err != nil {
		t.Fatal(err)
	}
	vectors, err := e.useVectors(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	x := vectors.photos
	if x.Len() != n || cap(x.ids) > n+16 || cap(x.vecs) > n*e.model.Dim+16 || cap(x.scales) > n+16 {
		t.Fatalf("load did not reserve its exact size: len=%d capacities=%d/%d/%d", x.Len(), cap(x.ids), cap(x.vecs), cap(x.scales))
	}
}
