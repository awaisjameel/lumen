package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestVideoProbeCacheDetectsChangesWithTheSameSizeAndWriteTime(t *testing.T) {
	d := (Decoders{}).WithVideoProbeCache()
	dir := t.TempDir()
	path := filepath.Join(dir, "video")
	replacement := filepath.Join(dir, "replacement")
	stamp := time.Unix(1_600_000_000, 0)
	write := func(path string, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "one")
	write(replacement, "two")
	time.Sleep(videoProbeQuiet)
	calls := 0
	load := func(ctx context.Context, _ string) (videoProbe, error) {
		calls++
		return videoProbe{video: videoInfo{Duration: int64(calls)}}, ctx.Err()
	}
	check := func(want int) {
		t.Helper()
		if got, err := d.probes.read(t.Context(), path, load); err != nil || calls != want || got.video.Duration != int64(want) {
			t.Fatalf("probe count %d, result %d, want %d: %v", calls, got.video.Duration, want, err)
		}
	}
	check(1)
	check(1)
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	time.Sleep(videoProbeQuiet)
	check(2)
	check(2)
	if runtime.GOOS == "windows" {
		write(path, "new")
		time.Sleep(videoProbeQuiet)
		check(3)
		check(3)
	}
}

func TestVideoProbeCacheDiscardsAResultWhenTheSourceChangesDuringProbe(t *testing.T) {
	cache := (Decoders{}).WithVideoProbeCache().probes
	path := filepath.Join(t.TempDir(), "video")
	if err := os.WriteFile(path, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.read(t.Context(), path, func(context.Context, string) (videoProbe, error) {
		return videoProbe{}, os.WriteFile(path, []byte("updated video"), 0o600)
	}); err == nil {
		t.Fatal("accepted the result for the changed source")
	}
	if _, found := cache.entries[path]; found {
		t.Fatal("kept the result for the changed source")
	}
}

func TestVideoProbeWaitersCanCancelAndReplaceACancelledOwner(t *testing.T) {
	cache := (Decoders{}).WithVideoProbeCache().probes
	path := filepath.Join(t.TempDir(), "video")
	if err := os.WriteFile(path, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(videoProbeQuiet)
	owner, cancelOwner := context.WithCancel(t.Context())
	defer cancelOwner()
	entered := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := cache.read(owner, path, func(ctx context.Context, _ string) (videoProbe, error) {
			close(entered)
			<-ctx.Done()
			return videoProbe{}, ctx.Err()
		})
		result <- err
	}()
	<-entered
	waiting, cancelWait := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancelWait()
	unexpected := errors.New("a second probe took the active probe's turn")
	never := func(context.Context, string) (videoProbe, error) { return videoProbe{}, unexpected }
	if _, err := cache.read(waiting, path, never); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting probe: %v", err)
	}
	cancelOwner()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("owner probe: %v", err)
	}
	want := videoProbe{video: videoInfo{Duration: 5000}}
	if _, err := cache.read(t.Context(), path, func(context.Context, string) (videoProbe, error) {
		return want, nil
	}); err != nil {
		t.Fatal(err)
	}
	if p, err := cache.read(t.Context(), path, never); err != nil || p.video.Duration != want.video.Duration {
		t.Fatalf("recovered probe: %+v, %v", p, err)
	}
}

func TestVideoProbeCacheKeepsOnlyRecentSmallResults(t *testing.T) {
	cache := (Decoders{}).WithVideoProbeCache().probes
	dir := t.TempDir()
	load := func(context.Context, string) (videoProbe, error) { return videoProbe{}, nil }
	for n := range videoProbeEntries + 1 {
		path := filepath.Join(dir, strconv.Itoa(n))
		if err := os.WriteFile(path, []byte("video"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(videoProbeQuiet)
	for n := range videoProbeEntries + 1 {
		if _, err := cache.read(t.Context(), filepath.Join(dir, strconv.Itoa(n)), load); err != nil {
			t.Fatal(err)
		}
	}
	if _, found := cache.entries[filepath.Join(dir, "0")]; found || len(cache.entries) != videoProbeEntries {
		t.Fatalf("cache count = %d, oldest retained = %t", len(cache.entries), found)
	}
	path := filepath.Join(dir, "large")
	if err := os.WriteFile(path, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(videoProbeQuiet)
	if _, err := cache.read(t.Context(), path, func(context.Context, string) (videoProbe, error) {
		return videoProbe{bytes: videoProbeBytes + 1}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, found := cache.entries[path]; found || len(cache.entries) != videoProbeEntries {
		t.Fatalf("cache count = %d, large retained = %t", len(cache.entries), found)
	}
}
