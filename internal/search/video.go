package search

import (
	"sync"

	"lumen/internal/store"
)

type videoMoment struct {
	at    int64
	scale float32
}

type videoGroup struct {
	asset   int64
	moments []videoMoment
	vectors []int8 // len(moments) * dim, in sample order
}

func (g *videoGroup) add(at int64, q []int8, scale float32) {
	g.moments = append(g.moments, videoMoment{at: at, scale: scale})
	g.vectors = append(g.vectors, q...)
}

// videoIndex keeps each video's vectors together. Ranking visits that group
// once and contributes only its strongest moment to the result.
type videoIndex struct {
	dim     int
	mu      sync.RWMutex
	groups  []videoGroup
	byAsset map[int64]int
}

func newVideoIndex(dim int) *videoIndex {
	return &videoIndex{dim: dim, byAsset: map[int64]int{}}
}

// add is called while loading an unpublished snapshot.
func (v *videoIndex) add(asset, at int64, q []int8, scale float32) {
	if len(q) != v.dim {
		return
	}
	i, ok := v.byAsset[asset]
	if !ok {
		i = len(v.groups)
		v.byAsset[asset] = i
		v.groups = append(v.groups, videoGroup{asset: asset})
	}
	v.groups[i].add(at, q, scale)
}

func (v *videoIndex) replace(asset int64, frames []store.FrameEmbedding) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if i, ok := v.byAsset[asset]; ok {
		last := len(v.groups) - 1
		if i != last {
			v.groups[i] = v.groups[last]
			v.byAsset[v.groups[i].asset] = i
		}
		v.groups[last] = videoGroup{}
		v.groups = v.groups[:last]
		delete(v.byAsset, asset)
	}
	for _, f := range frames {
		v.add(asset, f.At, f.Vec, f.Scale)
	}
}

// each visits sampled frames under the read lock. q is valid only in fn.
func (v *videoIndex) each(fn func(asset int64, q []int8, scale float32)) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	for _, g := range v.groups {
		for i, moment := range g.moments {
			fn(g.asset, g.vectors[i*v.dim:(i+1)*v.dim], moment.scale)
		}
	}
}

// bestMoment retains the first sampled moment when several are equally good.
func (v *videoIndex) bestMoment(i int, q []int8, qs, floor float32) (Hit, bool) {
	g := &v.groups[i]
	best := Hit{ID: g.asset}
	found := false
	for i, moment := range g.moments {
		score := cosine(g.vectors[i*v.dim:(i+1)*v.dim], moment.scale, q, qs)
		if score >= floor && (!found || score > best.Score) {
			best.Score, best.At = score, moment.at
			found = true
		}
	}
	return best, found
}
