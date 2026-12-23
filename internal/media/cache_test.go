package media

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"

	"lumen/internal/core"
)

// The indexer and a thumbnail rebuild can write the same asset at once; each
// file must end up whole (one writer's bytes), with no temporary files left.
func TestCacheWritesAreAtomic(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			data := bytes.Repeat([]byte{byte(i)}, 64<<10)
			if err := c.Write(7, Thumbs{Small: data, Large: data}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := os.ReadFile(c.Path(7, 256))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 64<<10 || !bytes.Equal(got, bytes.Repeat(got[:1], len(got))) {
		t.Errorf("thumbnail is a mix of writers (%d bytes)", len(got))
	}
	left, _ := filepath.Glob(filepath.Join(c.tmpDir(), "*"))
	if len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

// A crash can leave half-written files and frames of older versions; Sweep
// clears them, and an empty cached file counts as missing.
func TestSweepAndEmptyFiles(t *testing.T) {
	d := &countingDecoder{}
	c := NewCache(t.TempDir(), d)
	for _, p := range []string{filepath.Join(c.tmpDir(), "1.jpg.123.tmp"), filepath.Join(c.Dir, "frame-old", "00", "1", "0.jpg")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(c.SweepTemp(), c.SweepFrames(t.Context())); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(c.Dir, "*")); len(left) != 0 {
		t.Errorf("Sweep left %v", left)
	}

	thumb := c.Path(1, core.ThumbSmall)
	if err := os.MkdirAll(filepath.Dir(thumb), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(thumb, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.Ensure(t.Context(), 1, core.ThumbSmall, Original{Path: "photo.jpg", Kind: core.KindPhoto}); err != nil || d.calls != 1 {
		t.Fatalf("Ensure over an empty file: %v, %d decodes; want it rebuilt", err, d.calls)
	}
}

type countingDecoder struct {
	Decoder
	calls int
}

func (d *countingDecoder) Thumbnail(context.Context, string, core.Kind, int) (Thumbs, error) {
	d.calls++
	return Thumbs{Small: []byte("small"), Large: []byte("large")}, nil
}

func TestCancelledRebuildDoesNotStartDecoder(t *testing.T) {
	d := &countingDecoder{}
	c := NewCache(t.TempDir(), d)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	orig := Original{Path: "photo.jpg", Kind: core.KindPhoto, Orientation: 1}
	if err := c.Ensure(ctx, 1, core.ThumbSmall, orig); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled rebuild: %v", err)
	}
	if d.calls != 0 {
		t.Fatalf("cancelled decoder calls = %d", d.calls)
	}
	if err := c.Ensure(t.Context(), 1, core.ThumbSmall, orig); err != nil {
		t.Fatal(err)
	}
	if d.calls != 1 {
		t.Fatalf("retry decoder calls = %d", d.calls)
	}
}

func TestFrameSweepKeepsCurrentWritesInLiteralCacheDirectory(t *testing.T) {
	c := NewCache(filepath.Join(t.TempDir(), "cache[local]"), Decoders{})
	old := filepath.Join(c.Dir, "frame-old", "0.jpg")
	if err := os.MkdirAll(filepath.Dir(old), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := []byte("current")
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 16 {
			if err := c.Write(7, Thumbs{Small: data, Large: data}); err != nil {
				t.Error(err)
			}
			if err := c.lockedWrite(7, func() error { return c.writeAtomic(c.FramePath(7, 0), data) }); err != nil {
				t.Error(err)
			}
		}
	})
	for range 16 {
		if err := c.SweepFrames(t.Context()); err != nil {
			t.Error(err)
		}
	}
	wg.Wait()
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old frame remains: %v", err)
	}
	for _, path := range []string{c.Path(7, core.ThumbSmall), c.Path(7, core.ThumbLarge), c.FramePath(7, 0)} {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			t.Errorf("current cache file %s: %q, %v", path, got, err)
		}
	}
}

// Shutdown waits for the frame sweep, so a cancelled one stops between
// folders and leaves the rest for the next start.
func TestFrameSweepStopsWhenCancelled(t *testing.T) {
	c := NewCache(t.TempDir(), &countingDecoder{})
	old := filepath.Join(c.Dir, "frame-old")
	for _, id := range []string{"1", "2", "3"} {
		p := filepath.Join(old, id, "0.jpg")
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.SweepFrames(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled sweep: %v", err)
	}
	if left, _ := os.ReadDir(old); len(left) != 3 {
		t.Fatalf("cancelled sweep removed %d of 3 folders", 3-len(left))
	}
	if err := c.SweepFrames(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old frames still there: %v", err)
	}
}

// gatedDecoder holds every decode until it is let go, counting them.
type gatedDecoder struct {
	Decoder
	mu            sync.Mutex
	started, peak int
	running       int
	finish        chan struct{}
}

func (d *gatedDecoder) work(ctx context.Context) error {
	d.mu.Lock()
	d.started++
	d.running++
	d.peak = max(d.peak, d.running)
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.running--
		d.mu.Unlock()
	}()
	select {
	case <-d.finish:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *gatedDecoder) Thumbnail(ctx context.Context, _ string, _ core.Kind, _ int) (Thumbs, error) {
	return Thumbs{Small: []byte("small"), Large: []byte("large")}, d.work(ctx)
}

func (d *gatedDecoder) counts() (started, peak int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.started, d.peak
}

// A page whose thumbnails are gone asks for all of them at once. Only a few
// originals may be decoded together, and a picture whose request went away
// while it waited is not decoded at all.
func TestRebuildsAreBounded(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		d := &gatedDecoder{finish: make(chan struct{})}
		c := NewCache(dir, d)
		limit := cap(c.decoding)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		orig := Original{Path: "photo.jpg", Kind: core.KindPhoto}
		var kept, dropped sync.WaitGroup
		for id := range int64(limit) {
			kept.Go(func() {
				if err := c.Ensure(t.Context(), id+1, core.ThumbSmall, orig); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		for id := range int64(20) {
			dropped.Go(func() {
				if err := c.Ensure(ctx, id+30, core.ThumbSmall, orig); !errors.Is(err, context.Canceled) {
					t.Errorf("abandoned rebuild: %v, want context.Canceled", err)
				}
			})
		}
		synctest.Wait()
		if started, _ := d.counts(); started != limit {
			t.Errorf("%d originals decoding at once, want %d", started, limit)
		}
		cancel()
		dropped.Wait()
		close(d.finish)
		kept.Wait()
		if err := c.Ensure(t.Context(), 60, core.ThumbSmall, orig); err != nil {
			t.Errorf("rebuild after the page was left: %v", err)
		}
		if started, peak := d.counts(); started != limit+1 || peak != limit {
			t.Errorf("%d decodes, %d at once; want %d and %d", started, peak, limit+1, limit)
		}
	})
}

func TestRebuildLimitLeavesTheMachineRoom(t *testing.T) {
	for threads, want := range map[int]int{1: 1, 2: 1, 4: 2, 8: 4, 32: 4} {
		if got := rebuildLimit(threads); got != want {
			t.Errorf("rebuildLimit(%d) = %d, want %d", threads, got, want)
		}
	}
}
