package search

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"lumen/internal/store"
)

func TestRankingKeepsStableAssetTiesAndTheFirstMatchingMoment(t *testing.T) {
	vectors := assetVectors{photos: NewIndex(2), video: newVideoIndex(2)}
	q, scale := []int8{127, 0}, float32(1.0/127)
	for id := int64(5000); id > 0; id-- {
		vectors.photos.Put(id, q, scale)
	}
	// The best video and photo scores tie. A mean must never replace its moment,
	// and sample ties choose the first moment even when an earlier ID is loaded last.
	for _, id := range []int64{10, 4} {
		vectors.video.add(id, 200, q, scale)
		vectors.video.add(id, 500, q, scale)
	}
	vectors.video.add(1, 300, []int8{0, 127}, scale)
	query := []float32{1, 0}
	unavailable := map[int64]bool{2: true, 10: true}
	want := []Hit{{ID: 3, Score: 1}, {ID: 4, Score: 1, At: 200}, {ID: 5, Score: 1}, {ID: 6, Score: 1}}
	direct := []int64{99999, 10, 6, 5, 4, 3, 2, 1}
	broad := append(slices.Clone(direct), make([]int64, 700)...)
	for i := len(direct); i < len(broad); i++ {
		broad[i] = int64(10000 + i)
	}
	for _, among := range [][]int64{nil, direct, broad} {
		got, err := vectors.rank(t.Context(), query, 0.1, 4, among, unavailable)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("rank among %d IDs = %v, %v; want %v", len(among), got, err, want)
		}
	}
	// Clearing a video's moments restores its mean as a candidate.
	vectors.video.replace(1, nil)
	got, err := vectors.rank(t.Context(), query, 0.1, 1, nil, unavailable)
	if err != nil || !slices.Equal(got, []Hit{{ID: 1, Score: 1}}) {
		t.Fatalf("mean after clearing moments = %v, %v", got, err)
	}
}

func TestCancelledRankStopsWorkersAndDiscardsPartialHits(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var visited atomic.Int64
	const cancelAt = 10 * rankChunk
	hits, err := rank(ctx, 300_000, 1001, 0.1, func(i int) (Hit, bool) {
		if visited.Add(1) == cancelAt {
			cancel()
		}
		return Hit{ID: int64(i + 1), Score: 1}, true
	})
	if !errors.Is(err, context.Canceled) || hits != nil {
		t.Fatalf("cancelled ranking returned %d hits, %v", len(hits), err)
	}
	if calls := visited.Load(); calls >= 300_000 || calls < cancelAt {
		t.Fatalf("workers visited %d rows after cancellation", calls)
	}
}

func BenchmarkSearchRanking(b *testing.B) {
	for _, count := range []int{100_000, 300_000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			const dim = 768
			vectors := assetVectors{photos: NewIndex(dim), video: newVideoIndex(dim)}
			vectors.photos.reserve(count)
			query, q := make([]float32, dim), make([]int8, dim)
			query[0] = 1
			people := make([]int64, 0, count/1000)
			unavailable := make(map[int64]bool, count/100)
			for i := range count {
				id := int64(i + 1)
				q[0] = int8(i % 127)
				vectors.photos.Put(id, q, 1.0/127)
				switch {
				case i%101 == 0:
					people = append(people, id)
				case i%100 == 0:
					unavailable[id] = true
				}
				if i%10 == 0 {
					for at := range 12 {
						q[0] = int8((i + at*17) % 127)
						vectors.video.add(id, int64(at)*5000, q, 1.0/127)
					}
				}
			}
			for _, name := range []string{"broad", "people"} {
				b.Run(name, func(b *testing.B) {
					var among []int64
					if name == "people" {
						among = people
					}
					b.ReportAllocs()
					for b.Loop() {
						if hits, err := vectors.rank(b.Context(), query, 0.1, 1001, among, unavailable); err != nil || len(hits) == 0 {
							b.Fatalf("search returned %d hits, %v", len(hits), err)
						}
					}
				})
			}
		})
	}
}

func TestVideoReplacementRetainsTheOtherGroups(t *testing.T) {
	v := newVideoIndex(1)
	vectors := assetVectors{photos: NewIndex(1), video: v}
	for i := int64(1); i <= 3; i++ {
		v.replace(i, []store.FrameEmbedding{{At: i * 100, Vec: []int8{127}, Scale: 1.0 / 127}})
	}
	v.replace(2, []store.FrameEmbedding{{At: 900, Vec: []int8{127}, Scale: 1.0 / 127}})
	hits, err := vectors.rank(t.Context(), []float32{1}, 0.1, 3, nil, nil)
	want := []Hit{{ID: 1, Score: 1, At: 100}, {ID: 2, Score: 1, At: 900}, {ID: 3, Score: 1, At: 300}}
	if err != nil || !slices.Equal(hits, want) {
		t.Fatalf("rank after replacing a group = %v, %v; want %v", hits, err, want)
	}
}

func TestRankingCanReadWhileIndexingReplacesVideoMoments(t *testing.T) {
	v := newVideoIndex(2)
	vectors := assetVectors{photos: NewIndex(2), video: v}
	for id := int64(2); id < 10000; id++ {
		vectors.photos.Put(id, []int8{0, 127}, 1.0/127)
	}
	frame := func(at int64) []store.FrameEmbedding {
		return []store.FrameEmbedding{
			{At: at, Vec: []int8{127, 0}, Scale: 1.0 / 127},
			{At: at + 1, Vec: []int8{0, 127}, Scale: 1.0 / 127},
		}
	}
	v.replace(1, frame(100))
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 200 {
			v.replace(1, frame(int64(100+100*(i%2))))
		}
	}()
	defer func() { <-done }()
	for range 20 {
		hits, err := vectors.rank(t.Context(), []float32{1, 0}, 0.1, 10, nil, nil)
		if err != nil || len(hits) != 1 || hits[0].ID != 1 || (hits[0].At != 100 && hits[0].At != 200) {
			t.Fatalf("search during frame replacement = %v, %v", hits, err)
		}
	}
}
