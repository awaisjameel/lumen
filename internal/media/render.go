package media

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"lumen/internal/core"
	"lumen/internal/media/vips"
)

// Render limits bound one output, source admission, process lifetime and
// retained disk space. Very large sources keep their indexed preview until
// a tiled decoder exists; no full-resolution capability is inferred here.
const (
	RenderSide       = 4096 // the longest edge a render may have
	RenderSideMin    = 256  // and the shortest one worth asking for
	renderPixels     = 100_000_000
	renderBytes      = 64 << 20
	renderCacheBytes = 256 << 20
	renderVersion    = "srgb-upright-v2" // JPEG XL now retains its colour profile.
	// renderMemory is the render worker's job limit. It covers the worker, a
	// camera RAW it has developed (rawMemory) and the pixels it then holds.
	renderMemory = 1536 << 20
	// renderTimeout bounds one render: a RAW developed at full size and then
	// encoded, on battery.
	renderTimeout = 45 * time.Second
)

// CanRender reports whether known source dimensions fit the worker's budget.
func CanRender(width, height int) bool {
	return width > 0 && height > 0 && int64(width) <= renderPixels/int64(height)
}

// Renderer supplies a cancellable decode. Production runs it outside the
// engine so a native decoder cannot keep the UI or shutdown waiting.
type Renderer interface {
	Render(ctx context.Context, path string, orientation, side int) ([]byte, error)
}

// PageRenderer is a Renderer that can also render a page after a file's
// first (see Decoders.DecodePage).
type PageRenderer interface {
	RenderPage(ctx context.Context, path string, orientation, side, page int) ([]byte, error)
}

// ProcessRenderer launches the installed runtime in its private worker mode.
type ProcessRenderer struct{ Executable, FFmpeg, FFprobe, Raw, JXL string }

type renderInput struct {
	Path, FFmpeg, FFprobe, Raw, JXL string
	Orientation, Side, Page         int
	Operation                       string
}

// Render decodes one image in a cancellable, bounded worker process.
func (p ProcessRenderer) Render(ctx context.Context, path string, orientation, side int) ([]byte, error) {
	return p.RenderPage(ctx, path, orientation, side, 0)
}

// RenderPage is Render for one page of a file, counted from 0.
func (p ProcessRenderer) RenderPage(ctx context.Context, path string, orientation, side, page int) ([]byte, error) {
	return p.worker(ctx, renderInput{Path: path, FFmpeg: p.FFmpeg, FFprobe: p.FFprobe, Raw: p.Raw, JXL: p.JXL, Orientation: orientation, Side: side, Page: page})
}

// Inspect reads image metadata inside the same bounded native worker.
func (p ProcessRenderer) Inspect(ctx context.Context, path string) (core.MediaInspection, error) {
	data, err := p.worker(ctx, renderInput{Path: path, FFmpeg: p.FFmpeg, FFprobe: p.FFprobe, Raw: p.Raw, JXL: p.JXL, Operation: "inspect"})
	var info core.MediaInspection
	if err != nil {
		return info, err
	}
	err = json.Unmarshal(data, &info)
	return info, err
}

func (p ProcessRenderer) worker(ctx context.Context, in renderInput) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	input, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, p.Executable, "--render-worker")
	foreground(cmd)
	cmd.Stdin = bytes.NewReader(input)
	var output cappedBuffer
	cmd.Stdout = &output
	// Decoder diagnostics can contain arbitrarily large corrupt metadata.
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	cleanup, err := contain(cmd, renderMemory)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	defer cleanup()
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("render image: %w", err)
	}
	return output.Bytes(), nil
}

// errOutputBudget means a tool wrote more than renderBytes.
var errOutputBudget = errors.New("render output exceeds budget")

// cappedBuffer holds a tool's output up to limit, or renderBytes by default. The buffer is a field,
// not embedded: os/exec copies a tool's output with io.Copy, which would use
// an embedded bytes.Buffer's ReadFrom and never pass through Write, so the cap
// would bound nothing. full records a refused write: the tool then dies of its
// closed pipe, and its exit status would otherwise be all the caller learns.
type cappedBuffer struct {
	data  bytes.Buffer
	limit int
	full  bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	limit := b.limit
	if limit == 0 {
		limit = renderBytes
	}
	if len(p) > limit-b.data.Len() {
		b.full = true
		return 0, errOutputBudget
	}
	return b.data.Write(p)
}

// Bytes is what was written, valid until the next Write.
func (b *cappedBuffer) Bytes() []byte { return b.data.Bytes() }

// RenderWorker reads only its explicit input. It never opens a library,
// starts Wails, or alters originals. Native pixels use the indexer's existing
// upright sRGB path, so EXIF and colour conversion happen exactly once.
func RenderWorker(ctx context.Context, input io.Reader, output io.Writer) error {
	var in renderInput
	if err := json.NewDecoder(io.LimitReader(input, 64<<10)).Decode(&in); err != nil {
		return err
	}
	d := Decoders{FFmpeg: in.FFmpeg, FFprobe: in.FFprobe, Raw: in.Raw, JXL: in.JXL, foreground: true}
	if in.Operation == "inspect" {
		info, err := d.Inspect(ctx, in.Path, core.KindPhoto)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(info)
	}
	if in.Side < 1 || in.Side > RenderSide {
		return ErrUnsupported
	}
	m, err := d.Metadata(ctx, in.Path, core.KindPhoto)
	if err != nil {
		return err
	}
	if !CanRender(m.Width, m.Height) {
		return ErrUnsupported
	}
	im, err := d.DecodePage(ctx, in.Path, core.KindPhoto, in.Orientation, in.Side, in.Page)
	if err != nil {
		return err
	}
	jpeg, err := vips.JPEG(im.Pix, im.W, im.H, 92)
	if err != nil {
		return err
	}
	if im.Preview {
		jpeg = markPreview(jpeg)
	}
	_, err = output.Write(jpeg)
	return err
}

// previewMark is the JPEG comment a render carries when it shows a RAW
// file's embedded preview. It travels with the cached file, so a render read
// back from the cache still says what it is.
const (
	previewMark       = "lumen:embedded-preview"
	previewMarkOffset = 2 + 4 // the first marker, then the comment's marker and length
)

// markPreview adds previewMark to a JPEG, straight after its first marker.
func markPreview(jpeg []byte) []byte {
	if len(jpeg) < 2 {
		return jpeg
	}
	size := len(previewMark) + 2
	out := append(make([]byte, 0, len(jpeg)+size+2), jpeg[:2]...)
	out = append(out, 0xff, 0xfe, byte(size>>8), byte(size))
	out = append(out, previewMark...)
	return append(out, jpeg[2:]...)
}

// markedPreview reports whether a render carries previewMark.
func markedPreview(jpeg []byte) bool {
	return len(jpeg) >= previewMarkOffset+len(previewMark) && jpeg[2] == 0xff && jpeg[3] == 0xfe &&
		string(jpeg[previewMarkOffset:previewMarkOffset+len(previewMark)]) == previewMark
}

// Inspect uses the same admission slot as image rendering. Metadata requests
// must not multiply the native worker's memory budget while a render runs.
func (c *Cache) Inspect(ctx context.Context, path string, kind core.Kind) (core.MediaInspection, error) {
	if kind == core.KindPhoto {
		if inspector, ok := c.Renderer.(interface {
			Inspect(context.Context, string) (core.MediaInspection, error)
		}); ok {
			if err := c.takeRenderTurn(ctx); err != nil {
				return core.MediaInspection{}, err
			}
			defer func() { <-c.rendering }()
			return inspector.Inspect(ctx, path)
		}
	}
	if d, ok := c.Decoder.(Inspector); ok {
		return d.Inspect(ctx, path, kind)
	}
	return core.MediaInspection{}, ErrUnsupported
}

// Subtitles writes a video's text subtitle stream as WebVTT, from at ms on.
func (c *Cache) Subtitles(ctx context.Context, path string, index int, at int64, out io.Writer) error {
	d, ok := c.Decoder.(Subtitler)
	if !ok {
		return ErrUnsupported
	}
	return d.Subtitles(ctx, path, index, at, out)
}

func (c *Cache) takeRenderTurn(ctx context.Context) error {
	select {
	case c.rendering <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-c.rendering
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// PrepareRender describes the current viewing copy, making it if necessary.
func (c *Cache) PrepareRender(ctx context.Context, id int64, path string, orientation, side, page int) (core.RenderInfo, error) {
	_, info, err := c.renderCopy(ctx, id, path, orientation, side, page, false)
	return info, err
}

// OpenRender opens a validated copy for the current source revision. The
// caller closes it. A hit needs no worker or mutation turn, and an open copy
// remains readable if eviction or a settings clear removes its name.
func (c *Cache) OpenRender(ctx context.Context, id int64, path string, orientation, side, page int) (*os.File, core.RenderInfo, error) {
	return c.renderCopy(ctx, id, path, orientation, side, page, true)
}

func (c *Cache) renderCopy(ctx context.Context, id int64, path string, orientation, side, page int, keepOpen bool) (*os.File, core.RenderInfo, error) {
	info := core.RenderInfo{Page: page}
	if c.Renderer == nil || page < 0 {
		return nil, info, ErrUnsupported
	}
	side = min(max(side, RenderSideMin), RenderSide)
	render := func(ctx context.Context) ([]byte, error) { return c.Renderer.Render(ctx, path, orientation, side) }
	if page != 0 {
		pages, ok := c.Renderer.(PageRenderer)
		if !ok {
			return nil, info, ErrUnsupported
		}
		render = func(ctx context.Context) ([]byte, error) { return pages.RenderPage(ctx, path, orientation, side, page) }
	}

	dst, _, err := c.renderPath(ctx, path, id, orientation, side, &info)
	if err != nil {
		return nil, info, err
	}
	if f, header, err := openRender(ctx, dst, side, keepOpen); err == nil {
		header.describe(&info)
		return f, info, nil
	}

	if err := c.takeRenderTurn(ctx); err != nil {
		return nil, info, err
	}
	defer func() { <-c.rendering }()
	// The source or the cache may have changed while another worker had the turn.
	dst, before, err := c.renderPath(ctx, path, id, orientation, side, &info)
	if err != nil {
		return nil, info, err
	}
	f, header, err := openRender(ctx, dst, side, keepOpen)
	if err == nil {
		header.describe(&info)
		return f, info, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		c.renderSize = -1 // a damaged entry may have changed size on disk
	}
	jpeg, err := render(ctx)
	if err != nil {
		return nil, info, err
	}
	header, err = inspectRender(ctx, bytes.NewReader(jpeg), int64(len(jpeg)), side)
	if err != nil {
		return nil, info, err
	}
	after, err := os.Stat(path)
	if err != nil {
		return nil, info, err
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, info, errors.New("source changed during render")
	}
	replaced, err := c.trimRenders(ctx, dst, int64(len(jpeg)))
	if err != nil {
		return nil, info, err
	}
	if err := ctx.Err(); err != nil {
		return nil, info, err
	}
	if err := c.writeAtomic(dst, jpeg); err != nil {
		return nil, info, err
	}
	c.renderSize += int64(len(jpeg)) - replaced
	header.describe(&info)
	if !keepOpen {
		return nil, info, ctx.Err()
	}
	f, err = core.OpenShared(dst)
	if err != nil {
		return nil, info, err
	}
	if err := ctx.Err(); err != nil {
		_ = f.Close()
		return nil, info, err
	}
	return f, info, nil
}

func (c *Cache) renderPath(ctx context.Context, path string, id int64, orientation, side int, info *core.RenderInfo) (dst string, source os.FileInfo, err error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	source, err = os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	// Display rotation and flip are applied by the viewer and by export, so
	// they are not part of the key: changing them must not decode again.
	key := sha256.Sum256(fmt.Appendf(nil, "%s:%d:%d:%d:%d:%s", path, source.Size(), source.ModTime().UnixNano(), orientation, side, renderVersion))
	if info.Page != 0 { // the first page keeps the key it always had
		key = sha256.Sum256(fmt.Appendf(nil, "%x:page-%d", key, info.Page))
	}
	info.Revision = hex.EncodeToString(key[:])
	return filepath.Join(c.renderDir(), fmt.Sprintf("%d-%s.jpg", id, info.Revision)), source, nil
}

type renderHeader struct {
	width, height int
	preview       bool
}

func (h renderHeader) describe(info *core.RenderInfo) {
	info.Width, info.Height, info.Preview = h.width, h.height, h.preview
}

func openRender(ctx context.Context, path string, side int, keepOpen bool) (*os.File, renderHeader, error) {
	f, err := core.OpenShared(path)
	if err != nil {
		return nil, renderHeader{}, err
	}
	h, err := readRenderHeader(ctx, f, side)
	if err == nil && keepOpen {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil || !keepOpen {
		_ = f.Close()
		f = nil
	}
	return f, h, err
}

func readRenderHeader(ctx context.Context, f *os.File, side int) (renderHeader, error) {
	fi, err := f.Stat()
	if err != nil {
		return renderHeader{}, err
	}
	if !fi.Mode().IsRegular() {
		return renderHeader{}, ErrUnsupported
	}
	return inspectRender(ctx, f, fi.Size(), side)
}

// inspectRender checks the byte and dimension limits without reading the
// cached pixels. JPEG headers carry both the dimensions and the preview mark.
func inspectRender(ctx context.Context, src io.Reader, size int64, side int) (renderHeader, error) {
	if err := ctx.Err(); err != nil {
		return renderHeader{}, err
	}
	if size > renderBytes {
		return renderHeader{}, ErrUnsupported
	}
	r := bufio.NewReader(io.LimitReader(src, size))
	prefix, err := r.Peek(previewMarkOffset + len(previewMark))
	if err != nil && !errors.Is(err, io.EOF) {
		return renderHeader{}, err
	}
	preview := markedPreview(prefix)
	cfg, format, err := image.DecodeConfig(r)
	if err != nil {
		return renderHeader{}, err
	}
	if format != "jpeg" || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > side || cfg.Height > side {
		return renderHeader{}, ErrUnsupported
	}
	return renderHeader{width: cfg.Width, height: cfg.Height, preview: preview}, nil
}

func (c *Cache) renderDir() string { return filepath.Join(c.Dir, "render") }

func (c *Cache) renderEntries(ctx context.Context) (files []os.FileInfo, total int64, err error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	d, err := os.Open(c.renderDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	defer d.Close()
	// Windows supplies size and modification time in the directory listing.
	files, err = d.Readdir(-1)
	if err != nil {
		return nil, 0, err
	}
	files = slices.DeleteFunc(files, func(fi os.FileInfo) bool { return !fi.Mode().IsRegular() })
	for _, fi := range files {
		total += fi.Size()
	}
	return files, total, ctx.Err()
}

// trimRenders assumes the caller holds the mutation turn. Most writes fit
// using the running total. Remeasure on pressure, first use or damage, and
// order the files only when a measured write needs space.
func (c *Cache) trimRenders(ctx context.Context, dst string, incoming int64) (replaced int64, err error) {
	if c.renderSize >= 0 && c.renderSize+incoming <= renderCacheBytes {
		return 0, nil
	}
	files, total, err := c.renderEntries(ctx)
	if err != nil {
		return 0, err
	}
	c.renderSize = total
	name := filepath.Base(dst)
	for _, fi := range files {
		if fi.Name() == name {
			replaced = fi.Size()
			break
		}
	}
	if c.renderSize-replaced+incoming <= renderCacheBytes {
		return replaced, nil
	}
	slices.SortFunc(files, func(a, b os.FileInfo) int {
		if order := a.ModTime().Compare(b.ModTime()); order != 0 {
			return order
		}
		return cmp.Compare(a.Name(), b.Name())
	})
	for _, fi := range files {
		if c.renderSize-replaced+incoming <= renderCacheBytes {
			break
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if fi.Name() == name {
			continue
		}
		if err := os.Remove(filepath.Join(c.renderDir(), fi.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			// Something else holds it (a virus scanner, say): try the next copy.
			slog.Debug("trim rendered copies", "err", err)
			continue
		}
		c.renderSize -= fi.Size()
	}
	return replaced, nil
}

// RenderBytes is how much disk the viewing copies take now. Settings reads
// the disk so that a file removed outside Lumen is no longer counted there.
func (c *Cache) RenderBytes() (int64, error) {
	_, total, err := c.renderEntries(context.Background())
	return total, err
}

// ClearRenders deletes every viewing copy and returns the bytes freed. It
// takes the renderer's turn, so no copy is being written meanwhile. Originals,
// thumbnails and the library are outside this folder and are not touched.
func (c *Cache) ClearRenders(ctx context.Context) (int64, error) {
	if err := c.takeRenderTurn(ctx); err != nil {
		return 0, err
	}
	defer func() { <-c.rendering }()
	files, _, err := c.renderEntries(ctx)
	if err != nil {
		return 0, err
	}
	c.renderSize = -1 // a failed or cancelled clear must be remeasured
	var freed int64
	dir := c.renderDir()
	for _, fi := range files {
		if err := ctx.Err(); err != nil {
			return freed, err
		}
		if err := os.Remove(filepath.Join(dir, fi.Name())); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return freed, err
		}
		freed += fi.Size()
	}
	c.renderSize = 0
	return freed, nil
}
