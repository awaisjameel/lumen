package store

import (
	"context"
	"database/sql"
	"encoding/json"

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

// PersonFaceReview ranks the visible faces and reads the first page together so
// its IDs, total and details all describe the same snapshot.
func (s *Store) PersonFaceReview(ctx context.Context, id int64, limit int, rank func([]FaceRankInput) []int64) (core.FaceReview, error) {
	var review core.FaceReview
	err := s.read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, faceReviewRevision).Scan(&review.Revision); err != nil {
			return err
		}
		person, err := personByID(ctx, tx, id)
		if err != nil {
			return err
		}
		review.Person = person
		inputs, err := queryAll(ctx, tx, func(r *sql.Rows) (f FaceRankInput, err error) {
			var vec sql.RawBytes
			err = r.Scan(&f.ID, &f.ByUser, &vec)
			f.Vec = bytesFloat32(vec)
			return f, err
		}, `SELECT f.id, COALESCE(f.assigned_by = 'user', 0), f.vec
			FROM faces f JOIN assets a ON a.id = f.asset_id`+personFaceFilter+` ORDER BY a.taken_at DESC, f.id`, id)
		if err != nil {
			return err
		}
		review.IDs = rank(inputs)
		if err := ctx.Err(); err != nil {
			return err
		}
		review.Faces, err = faceReviewDetails(ctx, tx, id, review.IDs[:min(len(review.IDs), limit)])
		return err
	})
	return review, err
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
