package people

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"lumen/internal/ai"
	"lumen/internal/core"
	"lumen/internal/store"
)

func TestTheEngineGivesItsKeptStateBackOnceTheLibraryRests(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	held := func(idle time.Duration) bool {
		e := NewEngine(st, ai.FaceModel{Version: "test"})
		e.idle = idle
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.Run(ctx, func() {})
		}()
		// The first run follows the quiet period; the rest follows the run.
		time.Sleep(quiet + 3*time.Second)
		cancel()
		<-done // the state belongs to Run's goroutine until it has returned
		return e.state != nil
	}
	if !held(time.Hour) {
		t.Fatal("the engine kept no state after a run, so this test would prove nothing")
	}
	if held(time.Millisecond) {
		t.Fatal("the kept state outlived the idle time")
	}
}

func TestACorrectionIsNotHeldUpByFacesStillArriving(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		waited := func(edited bool) time.Duration {
			e := NewEngine(nil, ai.FaceModel{})
			ctx, cancel := context.WithCancel(t.Context())
			var indexer sync.WaitGroup
			defer indexer.Wait()
			defer cancel()
			indexer.Go(func() {
				for ctx.Err() == nil {
					e.Nudge() // faces keep coming in
					time.Sleep(time.Second / 10)
				}
			})
			time.Sleep(time.Second)
			start := time.Now()
			if edited {
				e.Edited()
			}
			if !e.settle(ctx, quiet) {
				t.Error("settling was cancelled")
			}
			return time.Since(start)
		}
		if got := waited(true); got != editQuiet {
			t.Errorf("a correction waited %v, want %v", got, editQuiet)
		}
		if got := waited(false); got != maxWait {
			t.Errorf("arriving faces alone waited %v, want %v", got, maxWait)
		}
	})
}

// The setting applies to the very next run, without loading everything again,
// and faces that were waiting for more photos become people.
func TestTheMinimumOfPhotosIsTheUsersToChange(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	src, err := st.AddSource(ctx, `C:\Photos`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(ctx, []store.IngestItem{{SourceID: src.ID, Path: `C:\Photos\a.jpg`, Kind: core.KindPhoto, Hash: []byte("a"), Size: 1}}); err != nil {
		t.Fatal(err)
	}
	w := newWorld(3, 1)
	if err := st.SaveFaces(ctx, "test", "test", []store.FaceResult{{AssetID: 1, Faces: []store.DetectedFace{{W: 0.2, H: 0.2, Sharpness: 50, Vec: w.face(0, 0).Vec}}}}); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(st, ai.FaceModel{Version: "test"})
	if c, faces, err := e.decide(ctx); err != nil || faces != 1 || len(c.NewPeople) != 0 {
		t.Fatalf("one photo at the default: %+v of %d faces, %v; want nobody new", c, faces, err)
	}
	kept := e.state
	if err := st.SetPersonMinPhotos(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if c, _, err := e.decide(ctx); err != nil || len(c.NewPeople) != 1 {
		t.Errorf("one photo at a minimum of one: %+v, %v; want one new person", c, err)
	}
	if e.state != kept {
		t.Error("changing the minimum threw the kept faces away")
	}
}
