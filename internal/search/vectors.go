package search

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// assetVectors keeps photo and video vectors together throughout their
// lifetime. The photo index includes the mean vector for each video.
type assetVectors struct {
	photos *Index
	video  *videoIndex
}

func (e *Engine) loadVectors(ctx context.Context) (*assetVectors, error) {
	started := time.Now()
	v := &assetVectors{photos: NewIndex(e.model.Dim), video: newVideoIndex(e.model.Dim)}
	if err := e.store.LoadEmbeddings(ctx, e.model.Version, v.photos.reserve, v.photos.Put); err != nil {
		return nil, fmt.Errorf("load embeddings: %w", err)
	}
	if err := v.video.load(func(add func(asset, at int64, q []int8, scale float32)) error {
		return e.store.VideoEmbeddings(ctx, e.model.Version, add)
	}); err != nil {
		return nil, fmt.Errorf("load video embeddings: %w", err)
	}
	slog.Info("search vectors loaded", "assets", v.photos.Len(), "took", time.Since(started).Round(time.Millisecond))
	return v, nil
}

func (e *Engine) useVectors(ctx context.Context) (*assetVectors, error) {
	e.tagMu.Lock()
	defer e.tagMu.Unlock()
	return e.useVectorsLocked(ctx)
}

// useVectorsLocked publishes only a complete snapshot. Commit uses the same
// lock, so a batch either belongs to this snapshot or updates it afterwards.
func (e *Engine) useVectorsLocked(ctx context.Context) (*assetVectors, error) {
	e.loadMu.Lock()
	if e.stopping {
		e.loadMu.Unlock()
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		e.loadMu.Unlock()
		return nil, err
	}
	if e.vectors == nil {
		ctx, cancel := context.WithCancel(ctx)
		e.vectorCancel = cancel
		e.loadMu.Unlock()

		v, err := e.loadVectors(ctx)
		cancelled := ctx.Err()
		e.loadMu.Lock()
		cancel()
		e.vectorCancel = nil
		e.loadMu.Unlock()
		if cancelled != nil {
			return nil, cancelled
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotLoaded, err)
		}
		e.vectors = v
	} else {
		e.loadMu.Unlock()
	}
	e.vectorUsed = time.Now()
	if e.vectorTimer == nil {
		e.vectorTimer = time.AfterFunc(vectorIdle, e.expireVectors)
	}
	return e.vectors, nil
}

func (e *Engine) expireVectors() {
	e.tagMu.Lock()
	defer e.tagMu.Unlock()
	if e.vectorTimer == nil {
		return
	}
	if left := vectorIdle - time.Since(e.vectorUsed); left > 0 {
		e.vectorTimer.Reset(left)
		return
	}
	e.dropVectors()
}

// dropVectors runs under tagMu. An in-flight search can finish with its
// snapshot, and background commits go straight to SQLite until the next use.
func (e *Engine) dropVectors() {
	if e.vectorTimer != nil {
		e.vectorTimer.Stop()
		e.vectorTimer = nil
	}
	e.vectors = nil
}
