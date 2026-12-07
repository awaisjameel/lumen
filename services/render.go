package services

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"sync"

	"lumen/internal/core"
	"lumen/internal/media"
	"lumen/internal/store"
)

type renderLifetime struct {
	sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	closing bool
	active  sync.WaitGroup
}

func (l *renderLifetime) start(ctx context.Context) {
	l.ctx, l.cancel = context.WithCancel(ctx)
}

func (l *renderLifetime) hold(ctx context.Context) (context.Context, func(), bool) {
	l.Lock()
	defer l.Unlock()
	if l.closing {
		return ctx, func() {}, false
	}
	l.active.Add(1)
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(l.ctx, cancel)
	return ctx, func() { stop(); cancel(); l.active.Done() }, true
}

func (l *renderLifetime) stop() {
	l.Lock()
	l.closing = true
	l.cancel()
	l.Unlock()
	l.active.Wait()
}

// Render prepares an upright sRGB viewing copy and describes its true
// resolution. The served URL still checks visibility on every request.
func (m *MediaService) Render(ctx context.Context, id int64, side int) (core.RenderInfo, error) {
	return m.RenderPage(ctx, id, side, 0)
}

// RenderPage is Render for one page of a file that holds several (a TIFF),
// counted from 0. A page the file does not hold is refused.
func (m *MediaService) RenderPage(ctx context.Context, id int64, side, page int) (core.RenderInfo, error) {
	unlocked := false
	visible, err := m.store.AssetVisible(ctx, id, false)
	if err != nil {
		return core.RenderInfo{}, err
	}
	if !visible {
		var release func()
		ctx, release, unlocked = m.gate.Hold(ctx)
		defer release()
		if !unlocked {
			return core.RenderInfo{}, store.ErrNotFound
		}
	}
	_, info, err := m.prepareRender(ctx, id, side, page, unlocked, false)
	return info, err
}

func (m *MediaService) prepareRender(ctx context.Context, id int64, side, page int, unlocked, serve bool) (*os.File, core.RenderInfo, error) {
	var info core.RenderInfo
	ctx, release, ok := m.renders.hold(ctx)
	if !ok {
		return nil, info, context.Canceled
	}
	defer release()
	f, err := m.store.AssetFile(ctx, id, unlocked)
	if err != nil {
		return nil, info, err
	}
	if f.Kind != core.KindPhoto {
		return nil, info, store.ErrNotFound
	}
	path, _, err := readableCopy(ctx, f.Paths)
	if err != nil {
		return nil, info, err
	}
	if page < 0 || page >= maxPages {
		return nil, info, store.ErrNotFound
	}
	var file *os.File
	if serve {
		file, info, err = m.cache.OpenRender(ctx, id, path, f.Orientation, side, page)
	} else {
		info, err = m.cache.PrepareRender(ctx, id, path, f.Orientation, side, page)
	}
	if err != nil {
		return nil, info, err
	}
	// A block may have changed while the worker was decoding the original.
	visible, err := m.store.AssetVisible(ctx, id, unlocked)
	if err != nil || !visible {
		if file != nil {
			_ = file.Close()
		}
		if err == nil {
			err = store.ErrNotFound
		}
		return nil, info, err
	}
	if page == 0 {
		info.Limited = info.Width < f.Width || info.Height < f.Height
	} else {
		// A later page can have different dimensions from the indexed first page.
		info.Limited = max(info.Width, info.Height) >= min(max(side, media.RenderSideMin), media.RenderSide)
	}
	return file, info, nil
}

// maxPages bounds the page a request may name, whatever a file declares.
const maxPages = 10_000

func (m *MediaService) serveRender(w http.ResponseWriter, r *http.Request, id int64, side int, unlocked bool) {
	page := 0
	if value := r.URL.Query().Get("page"); value != "" {
		var err error
		if page, err = strconv.Atoi(value); err != nil {
			http.NotFound(w, r)
			return
		}
	}
	file, info, err := m.prepareRender(r.Context(), id, side, page, unlocked, true)
	if !served(w, err, id) {
		return
	}
	defer file.Close()
	if r.URL.Query().Get("v") != info.Revision {
		http.Error(w, "source changed", http.StatusConflict)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	serveOpened(w, r, file, "image/jpeg")
}

func renderSide(value string) (int, bool) {
	n, err := strconv.Atoi(value)
	return n, err == nil && n >= media.RenderSideMin && n <= media.RenderSide
}
