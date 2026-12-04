package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sync"

	"lumen/internal/core"
)

// FaceRankInput carries only the data that decides the order of a face in review.
type FaceRankInput struct {
	ID     int64
	ByUser bool
	Vec    []float32
}

// The face journal counts assignment and vector changes. The event counters
// cover visibility and dates, which break ties between otherwise equal scores.
const faceReviewRevision = `SELECT (SELECT value FROM cluster_revision WHERE id = 1) + value + visible_value
	FROM event_revision WHERE id = 1`

var personFaceFilter = ` WHERE f.person_id = ?1 AND ` + visibleA + ` AND ` + faceShown + ` AND NOT ` + labelBlocked(core.BlockPerson, "f.person_id")

// FaceReviewReader holds at most the latest successfully read ranking. The
// budget is one MiB of IDs, including very large reviewed people.
type FaceReviewReader struct {
	store *Store
	rank  func(context.Context, []FaceRankInput) ([]int64, error)

	mu     sync.Mutex // Guards recent; its stored IDs are immutable.
	recent faceRanking
}

type faceRanking struct {
	person, revision int64
	ids              []int64
}

const faceReviewCacheLimit = (1 << 20) / 8

// NewFaceReviewReader uses rank to order a visible person's faces.
func NewFaceReviewReader(st *Store, rank func(context.Context, []FaceRankInput) ([]int64, error)) *FaceReviewReader {
	return &FaceReviewReader{store: st, rank: rank}
}

func (r *FaceReviewReader) cached(person, revision int64) []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.recent.person == person && r.recent.revision == revision {
		return r.recent.ids
	}
	return nil
}

func (r *FaceReviewReader) remember(person, revision int64, ids []int64) {
	if len(ids) > faceReviewCacheLimit {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// A slower read from an old snapshot must not evict a newer ranking.
	if r.recent.revision <= revision {
		r.recent = faceRanking{person, revision, slices.Clone(ids)}
	}
}

// Read uses a ranking only when its revision matches the current snapshot.
// The person and first page still come from that same visibility-checked read.
func (r *FaceReviewReader) Read(ctx context.Context, id int64, limit int) (core.FaceReview, error) {
	var review core.FaceReview
	cold := false
	err := r.store.read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, faceReviewRevision).Scan(&review.Revision); err != nil {
			return err
		}
		person, err := personByID(ctx, tx, id)
		if err != nil {
			return err
		}
		review.Person = person
		review.IDs = r.cached(id, review.Revision)
		if review.IDs == nil {
			cold = true
			inputs, err := faceRankInputs(ctx, tx, id)
			if err != nil {
				return err
			}
			review.IDs, err = r.rank(ctx, inputs)
			if err != nil {
				return err
			}
		}
		review.Faces, err = faceReviewDetails(ctx, tx, id, review.IDs[:min(len(review.IDs), max(limit, 0))])
		return err
	})
	if err != nil {
		return review, err
	}
	if err := ctx.Err(); err != nil {
		return core.FaceReview{}, err
	}
	if cold {
		r.remember(id, review.Revision, review.IDs)
	} else {
		review.IDs = slices.Clone(review.IDs)
	}
	return review, nil
}

func faceRankInputs(ctx context.Context, tx *sql.Tx, id int64) ([]FaceRankInput, error) {
	return queryAll(ctx, tx, func(r *sql.Rows) (f FaceRankInput, err error) {
		var vec sql.RawBytes
		err = r.Scan(&f.ID, &f.ByUser, &vec)
		f.Vec = bytesFloat32(vec)
		return f, err
	}, `SELECT f.id, COALESCE(f.assigned_by = 'user', 0), f.vec
		FROM faces f JOIN assets a ON a.id = f.asset_id`+personFaceFilter+` ORDER BY a.taken_at DESC, f.id`, id)
}

// PersonFacePage checks the ranking and visibility in the same read as the
// face details. A page cannot mix data from different rankings.
func (s *Store) PersonFacePage(ctx context.Context, id, revision int64, ids []int64) (core.FaceReviewPage, error) {
	page := core.FaceReviewPage{Faces: []core.Face{}}
	err := s.read(ctx, func(tx *sql.Tx) error {
		var current int64
		if err := tx.QueryRowContext(ctx, faceReviewRevision).Scan(&current); err != nil {
			return err
		}
		if current != revision {
			page.Stale = true
			return nil
		}
		faces, err := faceReviewDetails(ctx, tx, id, ids)
		if err != nil {
			return err
		}
		// A caller can only retrieve faces still eligible for this person's review.
		if len(faces) != len(ids) {
			page.Stale = true
			return nil
		}
		page.Faces = faces
		return nil
	})
	return page, err
}

func faceReviewDetails(ctx context.Context, tx *sql.Tx, id int64, ids []int64) ([]core.Face, error) {
	if len(ids) == 0 {
		return []core.Face{}, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, tx, scanFace, "SELECT "+faceColumns+
		` FROM json_each(?2) wanted CROSS JOIN faces f JOIN assets a ON a.id = f.asset_id LEFT JOIN people p ON p.id = f.person_id`+
		personFaceFilter+` AND f.id = wanted.value ORDER BY wanted.key`, id, string(list))
}
