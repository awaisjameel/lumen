package index

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"lumen/internal/ai"
	"lumen/internal/core"
	"lumen/internal/media"
	"lumen/internal/store"
)

type fakeImageEncoder struct {
	calls    int
	runs     []int  // inputs in each run
	threads  int    // CPU threads a run keeps busy: 0 is on the GPU
	onEncode func() // called in each run, if set
}

func (e *fakeImageEncoder) CPUThreads() int { return e.threads }
func (*fakeImageEncoder) Device() ai.Device { return ai.CPU }
func (e *fakeImageEncoder) Encode(inputs [][]byte) ([][]float32, error) {
	e.calls++
	e.runs = append(e.runs, len(inputs))
	if e.onEncode != nil {
		e.onEncode()
	}
	return make([][]float32, len(inputs)), nil
}

// fakeTurns hands out a fake model's turn, as model.acquire does, recording
// each one.
type fakeTurns struct {
	enc     *fakeImageEncoder
	err     error // the model won't load
	taken   int
	holding bool
}

func (f *fakeTurns) turn(ctx context.Context) (imageEncoder, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, func() {}, err
	}
	if f.err != nil {
		return nil, func() {}, f.err
	}
	f.taken++
	f.holding = true
	return f.enc, func() { f.holding = false }, nil
}

// fakeBatch is a model batch of two images per run on enc.
func fakeBatch(enc *fakeImageEncoder, cpu *cpuBudget) (*modelBatch, *fakeTurns) {
	turns := &fakeTurns{enc: enc}
	return &modelBatch{size: 2, turn: turns.turn, cpu: cpu}, turns
}

func TestImageBatchRunsTheModelOnlyWhenAskedAndTakesItsTurnPerRun(t *testing.T) {
	enc := &fakeImageEncoder{}
	batch, turns := fakeBatch(enc, newCPUBudget(4))
	enc.onEncode = func() {
		if !turns.holding {
			t.Error("the model ran outside its turn")
		}
	}
	done := 0
	for i := range 5 {
		if err := batch.add(t.Context(), []byte{byte(i)}, func([]float32) { done++ }); err != nil {
			t.Fatal(err)
		}
	}
	if enc.calls != 0 || turns.taken != 0 {
		t.Fatalf("adding inputs ran the model %d times in %d turns; want none", enc.calls, turns.taken)
	}
	if err := batch.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(enc.runs, []int{2, 2}) || done != 4 || turns.taken != 2 || turns.holding {
		t.Fatalf("run: model runs %v, %d inputs done, %d turns, holding %v; want two full runs in two turns, given back", enc.runs, done, turns.taken, turns.holding)
	}
	if err := batch.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(enc.runs, []int{2, 2, 1}) || done != 5 || turns.taken != 3 || turns.holding || batch.device != ai.CPU {
		t.Fatalf("flush: model runs %v, %d inputs done, %d turns, holding %v, device %q; want the short run last", enc.runs, done, turns.taken, turns.holding, batch.device)
	}
}

func TestImageBatchStopsWhenTheModelWontLoadButNotWhenCancelled(t *testing.T) {
	enc := &fakeImageEncoder{}
	ctx, cancel := context.WithCancel(t.Context())
	batch, turns := fakeBatch(enc, nil)
	if err := batch.add(t.Context(), []byte{1}, func([]float32) {}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := batch.flush(ctx); !errors.Is(err, context.Canceled) || batch.err != nil {
		t.Fatalf("flush while cancelled = %v, batch error %v; want cancelled, the model kept", err, batch.err)
	}
	broken := errors.New("load image model: broken")
	turns.err = broken
	if err := batch.flush(t.Context()); !errors.Is(err, broken) {
		t.Fatalf("flush = %v, want the load error", err)
	}
	if err := batch.add(t.Context(), []byte{2}, func([]float32) {}); !errors.Is(err, broken) || enc.calls != 0 {
		t.Fatalf("add after the model failed = %v, model calls = %d", err, enc.calls)
	}
}

func TestImageBatchOnTheCPUTakesItsThreadsFromTheBudget(t *testing.T) {
	budget := newCPUBudget(4)
	free := func() int {
		budget.mu.Lock()
		defer budget.mu.Unlock()
		return budget.free
	}
	holding, release, err := budget.acquire(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		ctx      context.Context
		threads  int
		wantFree int // during the run
	}{
		{"on the CPU", t.Context(), 2, 1},
		{"on the GPU", t.Context(), 0, 3},
		{"in work holding threads", holding, 2, 3},
	} {
		during := -1
		enc := &fakeImageEncoder{threads: c.threads, onEncode: func() { during = free() }}
		batch, _ := fakeBatch(enc, budget)
		if err := batch.add(c.ctx, []byte{1}, func([]float32) {}); err != nil {
			t.Fatal(err)
		}
		if err := batch.flush(c.ctx); err != nil {
			t.Fatal(err)
		}
		if during != c.wantFree || free() != 3 {
			t.Errorf("%s: %d of 4 threads free during the run (want %d), %d after (want 3)", c.name, during, c.wantFree, free())
		}
	}
	release()
}

func TestImageBatchDoesNotRunQueuedInputsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	enc := &fakeImageEncoder{}
	batch, _ := fakeBatch(enc, nil)
	if err := batch.add(ctx, []byte{1}, func([]float32) {}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := batch.add(ctx, []byte{2}, func([]float32) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("add after cancellation = %v", err)
	}
	if err := batch.flush(ctx); !errors.Is(err, context.Canceled) || enc.calls != 0 {
		t.Fatalf("flush after cancellation = %v, model calls = %d", err, enc.calls)
	}
}

func TestFacesDoNotStartDetectionAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := findFaces(ctx, nil, media.Image{}, 0, &store.FaceResult{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("detect after cancellation = %v", err)
	}
}

func TestCancelledStageDoesNotFetchMoreJobs(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ix := quiet(New(nil, core.Paths{}, nil, Models{}, &fakeEvents{}))
	fetches := 0
	runStage(ctx, ix, stage[int]{
		fetch: func(context.Context, int) ([]store.JobItem, error) {
			fetches++
			return nil, ctx.Err()
		},
	})
	if fetches != 0 {
		t.Fatalf("fetched %d times after cancellation", fetches)
	}
}

func TestStageIsAtWorkFromItsBatchUntilItRunsOut(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ix := quiet(New(nil, core.Paths{}, nil, Models{}, &fakeEvents{}))
	working := func() core.Working { ix.mu.Lock(); defer ix.mu.Unlock(); return ix.workingNow() }
	var during, paused core.Working
	var fetches atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		runStage(ctx, ix, stage[int]{
			name: core.StageThumbnail, work: workThumbnail, wake: make(chan struct{}),
			fetch: func(context.Context, int) ([]store.JobItem, error) {
				if fetches.Add(1) == 1 {
					return []store.JobItem{{AssetID: 1}}, nil
				}
				return nil, nil
			},
			process: func(context.Context, []store.JobItem) ([]int, error) {
				during = working()
				ix.SetPaused(true) // a held stage finishes its batch, but isn't at work
				paused = working()
				ix.SetPaused(false)
				return []int{1}, nil
			},
			save: func(context.Context, []int) error { return nil },
		})
	}()
	eventually(t, "the stage to run out", func() bool { return fetches.Load() > 1 && !working().Thumbnail })
	cancel()
	<-done // during and paused are written before it closes
	if during != (core.Working{Thumbnail: true}) || paused != (core.Working{}) {
		t.Fatalf("at work during its batch: %+v, while paused: %+v; want only thumbnails, then nothing", during, paused)
	}
}
