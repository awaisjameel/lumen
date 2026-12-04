package search

import (
	"context"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
)

const (
	// Small searches finish faster without starting parallel workers.
	rowsPerWorker = 2048
	rankChunk     = 128
)

// rank searches one row per asset and keeps a bounded top k with deterministic
// score and asset ID ordering. Cancelling a search releases its index reads
// after at most a chunk per worker, without admitting a partial ranking.
func rank(ctx context.Context, n, k int, floor float32, score func(int) (Hit, bool)) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if n == 0 || k <= 0 {
		return nil, nil
	}
	workers := max(1, min(runtime.GOMAXPROCS(0), n/rowsPerWorker))
	var next atomic.Int64
	scan := func() []Hit {
		top := make([]Hit, 0, min(2*k, (n+workers-1)/workers))
		var worst Hit
		trimmed := false
		for ctx.Err() == nil {
			lo := int(next.Add(rankChunk)) - rankChunk
			if lo >= n {
				break
			}
			hi := min(lo+rankChunk, n)
			for i := lo; i < hi; i++ {
				h, ok := score(i)
				if !ok || !(h.Score >= floor) || (trimmed && byScore(h, worst) >= 0) {
					continue
				}
				top = append(top, h)
				if len(top) == 2*k {
					slices.SortFunc(top, byScore)
					top = top[:k]
					worst, trimmed = top[k-1], true
				}
			}
		}
		slices.SortFunc(top, byScore)
		return top[:min(k, len(top))]
	}
	if workers == 1 {
		hits := scan()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return hits, nil
	}
	parts := make([][]Hit, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() { parts[w] = scan() })
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return mergeRanked(parts, k), nil
}

// mergeRanked keeps the global top k without collecting every worker's hits
// into a single unbounded sort. Each worker has already sorted its own part.
func mergeRanked(parts [][]Hit, k int) []Hit {
	var top, next []Hit
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		if len(top) == 0 {
			top = part
			continue
		}
		if next == nil {
			next = make([]Hit, 0, k)
		}
		a, b := top, part
		for len(a) > 0 && len(b) > 0 && len(next) < k {
			if byScore(a[0], b[0]) <= 0 {
				next, a = append(next, a[0]), a[1:]
			} else {
				next, b = append(next, b[0]), b[1:]
			}
		}
		rest := a
		if len(rest) == 0 {
			rest = b
		}
		next = append(next, rest[:min(len(rest), k-len(next))]...)
		top, next = next, top[:0]
	}
	return top
}

func (v *assetVectors) rank(ctx context.Context, query []float32, floor float32, k int, among []int64, unavailable map[int64]bool) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q, qs := Quantize(query)
	if qs == 0 || len(q) != v.photos.dim {
		return nil, nil
	}
	p, videos := v.photos, v.video
	videos.mu.RLock()
	defer videos.mu.RUnlock()
	p.mu.RLock()
	defer p.mu.RUnlock()

	photo := func(i int) (Hit, bool) {
		return Hit{ID: p.ids[i], Score: p.cos(i, q, qs)}, true
	}
	// The store supplies distinct eligible IDs. Direct lookup keeps selective
	// searches proportional to that person's library. For broad filters,
	// scanning the packed vectors avoids scattered position lookups.
	const sparseDivisor = 8
	if among != nil && len(among) <= max(len(p.ids), len(videos.groups))/sparseDivisor {
		return rank(ctx, len(among), k, floor, func(i int) (Hit, bool) {
			id := among[i]
			if unavailable[id] {
				return Hit{}, false
			}
			if group, ok := videos.byAsset[id]; ok {
				return videos.bestMoment(group, q, qs, floor)
			}
			if pos, ok := p.pos[id]; ok {
				return photo(pos)
			}
			return Hit{}, false
		})
	}
	var allowed map[int64]struct{}
	if among != nil {
		allowed = make(map[int64]struct{}, len(among))
		for i, id := range among {
			if i%rankChunk == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			allowed[id] = struct{}{}
		}
	}
	eligible := func(id int64) bool {
		_, held := allowed[id]
		return !unavailable[id] && (allowed == nil || held)
	}
	// Scan video groups first. Work is taken in chunks so workers can share
	// the longer groups and then move on to the packed photo rows.
	groups := len(videos.groups)
	return rank(ctx, groups+len(p.ids), k, floor, func(i int) (Hit, bool) {
		if i < groups {
			if !eligible(videos.groups[i].asset) {
				return Hit{}, false
			}
			return videos.bestMoment(i, q, qs, floor)
		}
		i -= groups
		id := p.ids[i]
		if _, video := videos.byAsset[id]; video || !eligible(id) {
			return Hit{}, false
		}
		return photo(i)
	})
}
