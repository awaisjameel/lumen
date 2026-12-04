package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/core"
)

type renderFunc func(context.Context, string, int, int) ([]byte, error)

type inspectionRenderer struct {
	renderFunc
	inspections int
}

func (r *inspectionRenderer) Inspect(context.Context, string) (core.MediaInspection, error) {
	r.inspections++
	return core.MediaInspection{Pages: 1}, nil
}

func TestImageInspectionWaitsForRenderingAndCancelsBeforeLaunchingAWorker(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	started, release := make(chan struct{}), make(chan struct{})
	r := &inspectionRenderer{renderFunc: func(context.Context, string, int, int) ([]byte, error) {
		close(started)
		<-release
		return renderJPEG(t, 4, 3), nil
	}}
	c.Renderer = r
	source := filepath.Join(t.TempDir(), "source.tiff")
	if err := os.WriteFile(source, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0)
		done <- err
	}()
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.Inspect(ctx, source, core.KindPhoto)
	close(release)
	if !errors.Is(err, context.Canceled) || r.inspections != 0 {
		t.Fatalf("inspection escaped render admission: %v, %d calls", err, r.inspections)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := c.Inspect(t.Context(), source, core.KindPhoto); err != nil || r.inspections != 1 {
		t.Fatalf("released admission was not reusable: %v", err)
	}
}

func (f renderFunc) Render(ctx context.Context, path string, orientation, side int) ([]byte, error) {
	return f(ctx, path, orientation, side)
}

func cachedRenderPath(ctx context.Context, c *Cache, id int64, source string, orientation, side, page int) (string, core.RenderInfo, error) {
	file, info, err := c.OpenRender(ctx, id, source, orientation, side, page)
	if err != nil {
		return "", info, err
	}
	return file.Name(), info, file.Close()
}

func renderJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRenderCacheIsKeyedBySourceRevisionAndRequestedSize(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	source := filepath.Join(t.TempDir(), "source.tiff")
	if err := os.WriteFile(source, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	c.Renderer = renderFunc(func(context.Context, string, int, int) ([]byte, error) { calls++; return renderJPEG(t, 400, 200), nil })
	a, info, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0)
	if err != nil || info.Width != 400 || info.Height != 200 {
		t.Fatalf("render: %+v %v", info, err)
	}
	b, _, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0)
	if err != nil || a != b || calls != 1 {
		t.Fatalf("cache was not reused: %v %d", err, calls)
	}
	b, _, err = cachedRenderPath(t.Context(), c, 1, source, 1, 512, 0)
	if err != nil || a == b || calls != 2 {
		t.Fatalf("requested size did not invalidate: %v %d", err, calls)
	}
	b, _, err = cachedRenderPath(t.Context(), c, 1, source, 6, 1024, 0)
	if err != nil || a == b || calls != 3 {
		t.Fatalf("orientation did not invalidate: %v %d", err, calls)
	}
	b, _, err = cachedRenderPath(t.Context(), c, 2, source, 1, 1024, 0)
	if err != nil || a == b || calls != 4 {
		t.Fatalf("assets shared the same cache entry: %v %d", err, calls)
	}
	if err := os.WriteFile(source, []byte("changed source"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _, err = cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0)
	if err != nil || a == b || calls != 5 {
		t.Fatalf("source did not invalidate: %v %d", err, calls)
	}
}

func TestRenderHitsBypassTheWorkerAndRemainReadableAfterClear(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	ctx := t.Context()
	source := filepath.Join(t.TempDir(), "source.tiff")
	if err := os.WriteFile(source, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	pixels := renderJPEG(t, 32, 24)
	calls := 0
	c.Renderer = renderFunc(func(context.Context, string, int, int) ([]byte, error) {
		calls++
		return pixels, nil
	})
	_, fresh, err := cachedRenderPath(ctx, c, 1, source, 1, 1024, 0)
	if err != nil {
		t.Fatal(err)
	}

	if err := c.takeRenderTurn(ctx); err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	file, hit, err := c.OpenRender(wait, 1, source, 1, 1024, 0)
	<-c.rendering
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if hit != fresh || calls != 1 {
		t.Fatalf("hit = %+v, want %+v from a single decode, got %d", hit, fresh, calls)
	}
	freed, err := c.ClearRenders(ctx)
	if err != nil || freed != int64(len(pixels)) {
		t.Fatalf("clear freed %d bytes: %v", freed, err)
	}
	got, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(got, pixels) {
		t.Fatalf("open copy lost or skipped bytes after clear: read %d, %v", len(got), err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if size, err := c.RenderBytes(); err != nil || size != 0 || c.renderSize != 0 {
		t.Fatalf("cache still holds %d bytes after clear (ledger %d): %v", size, c.renderSize, err)
	}
	if _, _, err := cachedRenderPath(ctx, c, 1, source, 1, 1024, 0); err != nil || calls != 2 {
		t.Fatalf("viewing again did not rebuild the cleared copy: %v, %d calls", err, calls)
	}
	if c.renderSize != int64(len(pixels)) {
		t.Fatalf("ledger = %d, want %d", c.renderSize, len(pixels))
	}
}

func TestRenderHeaderLeavesThePixelDataUnread(t *testing.T) {
	marked := markPreview(renderJPEG(t, 400, 200))
	// An APP2 segment larger than the read buffer represents extra JPEG metadata.
	const metadata = 20 << 10
	segment := make([]byte, 4+metadata)
	segment[0], segment[1] = 0xff, 0xe2
	segment[2], segment[3] = byte((metadata+2)>>8), byte((metadata+2)%256)
	const afterPreview = previewMarkOffset + len(previewMark)
	data := append(bytes.Clone(marked[:afterPreview]), segment...)
	data = append(data, marked[afterPreview:]...)
	data = append(data, make([]byte, 4<<20)...)
	size := int64(len(data))
	r := &io.LimitedReader{R: bytes.NewReader(data), N: size}
	got, err := inspectRender(t.Context(), r, size, 1024)
	if err != nil || got != (renderHeader{width: 400, height: 200, preview: true}) {
		t.Fatalf("render header = %+v, %v", got, err)
	}
	if read := size - r.N; read > metadata+(8<<10) {
		t.Fatalf("read %d bytes to check a JPEG header with %d bytes of extra metadata", read, metadata)
	}
}

func TestRenderCacheMakesOversizedOrCorruptSavedCopiesAgain(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	source := filepath.Join(t.TempDir(), "original.tiff")
	if err := os.WriteFile(source, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Renderer = renderFunc(func(context.Context, string, int, int) ([]byte, error) {
		return markPreview(renderJPEG(t, 400, 200)), nil
	})
	dst, fresh, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0)
	if err != nil || !fresh.Preview {
		t.Fatalf("initial render = %+v, %v", fresh, err)
	}
	_, hit, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0)
	if err != nil || hit != fresh {
		t.Fatalf("cached render = %+v, %v, want %+v", hit, err, fresh)
	}
	if err := os.Truncate(dst, renderBytes+1); err != nil {
		t.Fatal(err)
	}
	damaged := map[string][]byte{"empty": {}, "zeros": make([]byte, 4096), "corrupt": []byte("corrupt render")}
	for _, name := range []string{"oversized", "empty", "zeros", "corrupt"} {
		if data, ok := damaged[name]; ok {
			if err := os.WriteFile(dst, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, again, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0); err != nil || again != fresh {
			t.Fatalf("%s cached render = %+v, %v, want it made again as %+v", name, again, err, fresh)
		}
		if data, err := os.ReadFile(dst); err != nil || !bytes.Equal(data, markPreview(renderJPEG(t, 400, 200))) {
			t.Fatalf("%s cached render was left on disk (%d bytes, %v)", name, len(data), err)
		} else if c.renderSize != int64(len(data)) {
			t.Fatalf("%s replacement left %d bytes in the ledger, want %d", name, c.renderSize, len(data))
		}
	}
	// A copy that is there must not answer for a request that has gone.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := cachedRenderPath(ctx, c, 1, source, 1, 1024, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
}

func TestRenderCacheIgnoresDirectoriesWhenTrimming(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	dir := c.renderDir()
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i, name := range []string{"held", "older.jpg", "newer.jpg"} {
		path := filepath.Join(dir, name)
		if name == "held" {
			if err := os.MkdirAll(filepath.Join(path, "inside"), 0o750); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(path, make([]byte, 20), 0o600); err != nil {
			t.Fatal(err)
		}
		when := now.Add(time.Duration(i-3) * time.Minute)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.trimRenders(t.Context(), filepath.Join(dir, "pending.jpg"), renderCacheBytes-20); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != "held" || entries[1].Name() != "newer.jpg" {
		t.Fatalf("trim left %v, %v, want the held entry and the newest", entries, err)
	}
}

func TestRenderCacheTrimsOnlyAsManyOldestFilesAsNeeded(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	dir := c.renderDir()
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	timePoint := time.Now().Add(-time.Hour)
	for i, name := range []string{"middle.jpg", "newest.jpg", "oldest.jpg"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, make([]byte, 20), 0o600); err != nil {
			t.Fatal(err)
		}
		when := timePoint.Add(time.Duration((i+1)%3) * time.Minute)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.trimRenders(t.Context(), filepath.Join(dir, "pending.jpg"), renderCacheBytes-60); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 3 {
		t.Fatalf("full cache lost entries: %v, %v", entries, err)
	}
	if _, err := c.trimRenders(t.Context(), filepath.Join(dir, "pending.jpg"), renderCacheBytes-40); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != "middle.jpg" || entries[1].Name() != "newest.jpg" {
		t.Fatalf("trim left %v, %v, want middle and newest", entries, err)
	}
}

func TestRenderRefusesChangedSourcesAndInvalidOutputs(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	source := filepath.Join(t.TempDir(), "source.tiff")
	if err := os.WriteFile(source, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Renderer = renderFunc(func(context.Context, string, int, int) ([]byte, error) {
		if err := os.WriteFile(source, []byte("changed"), 0o600); err != nil {
			t.Fatal(err)
		}
		return renderJPEG(t, 400, 200), nil
	})
	if _, _, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0); err == nil {
		t.Fatal("published a stale decode")
	}
	c.Renderer = renderFunc(func(context.Context, string, int, int) ([]byte, error) { return []byte("not pixels"), nil })
	if _, _, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0); err == nil {
		t.Fatal("published corrupt output")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := cachedRenderPath(ctx, c, 1, source, 1, 1024, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(c.Dir, "render"))
	if err == nil && len(entries) != 0 {
		t.Fatal("failed output entered the render cache")
	}
}

// pagedRenderer renders each page as a picture as wide as its number says.
type pagedRenderer struct {
	t     *testing.T
	calls []int
}

func (r *pagedRenderer) Render(ctx context.Context, path string, orientation, side int) ([]byte, error) {
	return r.RenderPage(ctx, path, orientation, side, 0)
}

func (r *pagedRenderer) RenderPage(_ context.Context, _ string, _, _, page int) ([]byte, error) {
	r.calls = append(r.calls, page)
	return renderJPEG(r.t, 8+page, 8), nil
}

func TestEachPageOfAFileIsRenderedAndCachedOnItsOwn(t *testing.T) {
	c := NewCache(t.TempDir(), Decoders{})
	r := &pagedRenderer{t: t}
	c.Renderer = r
	source := filepath.Join(t.TempDir(), "scan.tiff")
	if err := os.WriteFile(source, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, a, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0)
	if err != nil {
		t.Fatal(err)
	}
	third, b, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	if first == third || a.Revision == b.Revision || a.Width != 8 || b.Width != 10 || a.Page != 0 || b.Page != 2 {
		t.Fatalf("pages share a render: %+v at %s, %+v at %s", a, first, b, third)
	}
	// The first page is the same render RenderFile always made; both are cached.
	if again, info, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 0); err != nil || again != first || info.Revision != a.Revision {
		t.Fatalf("the first page moved: %s, %v", again, err)
	}
	if _, _, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 2); err != nil || len(r.calls) != 2 {
		t.Fatalf("renders = %v, %v; want one for each page", r.calls, err)
	}
	// A renderer that knows nothing of pages is not asked for one.
	c.Renderer = renderFunc(func(context.Context, string, int, int) ([]byte, error) { return renderJPEG(t, 8, 8), nil })
	if _, _, err := cachedRenderPath(t.Context(), c, 1, source, 1, 1024, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}
