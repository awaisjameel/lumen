package people

import (
	"cmp"
	"context"
	"slices"

	"lumen/internal/ai"
	"lumen/internal/store"
)

// OddOnesFirst orders face IDs least like the rest first, so a mistake in who is who shows at the
// top of the review. Faces the user placed go last: they are settled.
func OddOnesFirst(ctx context.Context, faces []store.FaceRankInput) ([]int64, error) {
	if len(faces) == 0 {
		return []int64{}, ctx.Err()
	}
	// Faces made by an earlier face model (during an upgrade) can have
	// vectors of another length: the length most faces have sets the mean,
	// and the others don't count towards it and score as unlike it.
	lengths := map[int]int{}
	for i, f := range faces {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lengths[len(f.Vec)]++
	}
	dim := 0
	for n, count := range lengths {
		if count > lengths[dim] || (count == lengths[dim] && n > dim) {
			dim = n
		}
	}
	mean := make([]float32, dim)
	for i, f := range faces {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(f.Vec) == len(mean) {
			add(mean, f.Vec)
		}
	}
	type scoredFace struct {
		index int
		score float32
	}
	all := make([]scoredFace, len(faces))
	for i, f := range faces {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var score float32
		if len(f.Vec) == len(mean) {
			score = ai.Dot(f.Vec, mean)
		}
		all[i] = scoredFace{i, score}
	}
	slices.SortFunc(all, func(a, b scoredFace) int {
		if faces[a.index].ByUser != faces[b.index].ByUser {
			if faces[a.index].ByUser {
				return 1
			}
			return -1
		}
		if byScore := cmp.Compare(a.score, b.score); byScore != 0 {
			return byScore
		}
		return cmp.Compare(a.index, b.index)
	})
	out := make([]int64, len(all))
	for i, x := range all {
		out[i] = faces[x.index].ID
	}
	return out, ctx.Err()
}
