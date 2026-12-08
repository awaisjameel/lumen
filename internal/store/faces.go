package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"lumen/internal/core"
)

// DetectedFace is one face the faces stage found.
type DetectedFace struct {
	Frame      int64   // video frame time in ms; 0 for photos
	X, Y, W, H float32 // box, as fractions of the upright photo
	Score      float32 // detection confidence
	Sharpness  float32 // detail in the aligned face (ai.Identity)
	Yaw        float32 // head turn (ai.Face.Yaw)
	Vec        []float32
}

// FaceResult is the outcome of the faces stage for one asset.
type FaceResult struct {
	AssetID int64
	Faces   []DetectedFace
	Err     string
	Skipped bool // nothing to look at (an undecodable format, or a video without frames)
	// Unchanged: the faces found at the job's prior version stand (see
	// JobItem.Prior); nothing but the version is saved.
	Unchanged bool
}

// WithFaces returns which of ids have faces found in them.
func (s *Store) WithFaces(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	found, err := queryAll(ctx, s.r, func(r *sql.Rows) (id int64, err error) {
		err = r.Scan(&id)
		return id, err
	}, `SELECT ids.value FROM json_each(?) ids
		WHERE EXISTS (SELECT 1 FROM faces WHERE asset_id = ids.value)`, string(list))
	for _, id := range found {
		out[id] = true
	}
	return out, err
}

// SaveFaces stores a batch of face results made by model and closes their
// jobs at the stage's version. A photo seen again (by a newer model) keeps
// who is in it: each new face takes over the old face at the same spot, with
// its person and the user's corrections. Face blocks follow in the same
// transaction (see saveFaceBlocks), so a new photo of a blocked face is hidden
// by the commit that saves it.
func (s *Store) SaveFaces(ctx context.Context, model, version string, rs []FaceResult) error {
	return s.SaveFaceVersions(ctx, model, StageVersion{Photo: version, Video: version}, rs)
}

// SaveFaceVersions saves faces at their media-kind-specific stage versions.
func (s *Store) SaveFaceVersions(ctx context.Context, model string, version StageVersion, rs []FaceResult) error {
	if len(rs) == 0 {
		return nil
	}
	previous := make(map[int64][]storedBox, len(rs))
	for _, r := range rs {
		if r.replacesFaces() {
			previous[r.AssetID] = nil
		}
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := time.Now().Unix()
		if err := readFaceBoxes(ctx, tx, previous); err != nil {
			return err
		}
		// A repeated detection still closes its job and reconciles face blocks.
		// Only a changed row needs to invalidate selection and clustering.
		upd, err := tx.PrepareContext(ctx, `UPDATE faces
			SET (at_ms, x, y, w, h, score, sharpness, yaw, model, vec) = (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)
			WHERE id = ?11 AND (at_ms, x, y, w, h, score, sharpness, yaw, model, vec)
				IS NOT (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)`)
		if err != nil {
			return err
		}
		defer upd.Close()
		ins, err := tx.PrepareContext(ctx, `INSERT INTO faces (asset_id, at_ms, x, y, w, h, score, sharpness, yaw, model, vec)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer ins.Close()
		del, err := tx.PrepareContext(ctx, "DELETE FROM faces WHERE id = ?")
		if err != nil {
			return err
		}
		defer del.Close()
		job, err := prepareVersionedJobUpdate(ctx, tx, version)
		if err != nil {
			return err
		}
		defer job.Close()

		var saved []savedFaces
		for _, r := range rs {
			if r.replacesFaces() {
				before, first := previous[r.AssetID]
				if !first {
					// A repeated asset in this batch sees the result saved immediately before it.
					pending := map[int64][]storedBox{r.AssetID: nil}
					if err := readFaceBoxes(ctx, tx, pending); err != nil {
						return err
					}
					before = pending[r.AssetID]
				}
				delete(previous, r.AssetID)
				took := matchFaces(before, r.Faces)
				ids := make([]int64, len(r.Faces))
				for i, f := range r.Faces {
					var err error
					if id := took[i]; id != 0 {
						ids[i] = id
						_, err = upd.ExecContext(ctx, f.Frame, f.X, f.Y, f.W, f.H, f.Score, f.Sharpness, f.Yaw, model, float32Bytes(f.Vec), id)
					} else {
						var res sql.Result
						res, err = ins.ExecContext(ctx, r.AssetID, f.Frame, f.X, f.Y, f.W, f.H, f.Score, f.Sharpness, f.Yaw, model, float32Bytes(f.Vec))
						if err == nil {
							ids[i], err = res.LastInsertId()
						}
					}
					if err != nil {
						return err
					}
				}
				saved = append(saved, savedFaces{asset: r.AssetID, faces: r.Faces, ids: ids})
				for _, b := range before {
					if !slices.Contains(took, b.id) {
						if _, err := del.ExecContext(ctx, b.id); err != nil {
							return err
						}
					}
				}
			}
			if err := execJob(ctx, job, r.AssetID, core.StageFaces, version.Photo, jobStatus(r.Err, r.Skipped), r.Err, now); err != nil {
				return err
			}
		}
		if err := saveFaceBlocks(ctx, tx, model, saved); err != nil {
			return err
		}
		return dropEmptyPeople(ctx, tx)
	})
}

func (r FaceResult) replacesFaces() bool {
	return r.Err == "" && !r.Skipped && !r.Unchanged
}

// readFaceBoxes looks up only the results being replaced, in the writer's
// snapshot so each box is matched against the current rows and corrections.
func readFaceBoxes(ctx context.Context, tx *sql.Tx, byAsset map[int64][]storedBox) error {
	if len(byAsset) == 0 {
		return nil
	}
	ids, err := json.Marshal(slices.Collect(maps.Keys(byAsset)))
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT asset_id, id, at_ms, x, y, w, h FROM faces
		WHERE asset_id IN (SELECT value FROM json_each(?)) ORDER BY asset_id, id`, string(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var asset int64
		var f storedBox
		if err := rows.Scan(&asset, &f.id, &f.Frame, &f.X, &f.Y, &f.W, &f.H); err != nil {
			return err
		}
		byAsset[asset] = append(byAsset[asset], f)
	}
	return rows.Err()
}

// box is a face box as fractions of the photo.
type box struct{ X, Y, W, H float32 }

type storedBox struct {
	id    int64
	Frame int64
	box
}

// matchFaces pairs new faces with stored ones at the same spot (boxes
// overlapping by at least half), best overlaps first. took[i] is the stored
// face new face i replaces, or 0.
func matchFaces(before []storedBox, now []DetectedFace) []int64 {
	type pair struct {
		i   int
		id  int64
		iou float32
	}
	var pairs []pair
	for i, f := range now {
		for _, b := range before {
			if f.Frame-b.Frame > 1000 || b.Frame-f.Frame > 1000 {
				continue
			}
			if v := overlap(b.box, box{f.X, f.Y, f.W, f.H}); v >= 0.5 {
				pairs = append(pairs, pair{i, b.id, v})
			}
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int { return cmp.Compare(b.iou, a.iou) })
	took := make([]int64, len(now))
	for _, p := range pairs {
		if took[p.i] == 0 && !slices.Contains(took, p.id) {
			took[p.i] = p.id
		}
	}
	return took
}

// overlap is the intersection over union of two boxes.
func overlap(a, b box) float32 {
	iw := min(a.X+a.W, b.X+b.W) - max(a.X, b.X)
	ih := min(a.Y+a.H, b.Y+b.H) - max(a.Y, b.Y)
	if iw <= 0 || ih <= 0 {
		return 0
	}
	inter := iw * ih
	return inter / (a.W*a.H + b.W*b.H - inter)
}

// ClusterFace is a face as clustering sees it.
type ClusterFace struct {
	ID, AssetID int64
	Frame       int64   // sampled video frame; 0 for photos
	Person      int64   // 0 = nobody yet
	ByUser      bool    // the user put it with Person: it never moves
	Sharpness   float32 // see DetectedFace
	Yaw         float32
	Vec         []float32
}

const clusterFaceColumns = `f.id, f.asset_id, f.at_ms, COALESCE(f.person_id, 0), COALESCE(f.assigned_by = 'user', 0), f.sharpness, f.yaw, f.vec`

func scanClusterFace(r *sql.Rows) (f ClusterFace, err error) {
	var vec sql.RawBytes
	err = r.Scan(&f.ID, &f.AssetID, &f.Frame, &f.Person, &f.ByUser, &f.Sharpness, &f.Yaw, &vec)
	f.Vec = bytesFloat32(vec)
	return f, err
}

// ClusterPerson is a person as clustering sees them.
type ClusterPerson struct {
	ID int64
	// Confirmed: the user named or blocked them, marked them as themself or
	// gave them a relationship, so they are never merged into anyone
	// automatically (a block or relationship must not move to someone else).
	Confirmed bool
}

// Rejection is the user saying a face is not a person.
type Rejection struct{ Face, Person int64 }

// ClusterData returns what clustering works from: the faces made by model in
// present photos that are neither hidden nor trashed, every person, and the
// user's rejections, from one snapshot. Blocks do not stop recognition.
func (s *Store) ClusterData(ctx context.Context, model string) ([]ClusterFace, []ClusterPerson, []Rejection, error) {
	var faces []ClusterFace
	var people []ClusterPerson
	var rejections []Rejection
	err := s.read(ctx, func(tx *sql.Tx) (err error) {
		faces, people, rejections, err = clusterData(ctx, tx, model)
		return err
	})
	return faces, people, rejections, err
}

func clusterData(ctx context.Context, q querier, model string) ([]ClusterFace, []ClusterPerson, []Rejection, error) {
	faces, err := queryAll(ctx, q, scanClusterFace, `SELECT `+clusterFaceColumns+`
		FROM faces f JOIN assets a ON a.id = f.asset_id
		WHERE f.model = ? AND `+baseVisibleA+` ORDER BY f.id`, model)
	if err != nil {
		return nil, nil, nil, err
	}
	people, rejections, err := clusterCorrections(ctx, q)
	return faces, people, rejections, err
}

func clusterCorrections(ctx context.Context, q querier) ([]ClusterPerson, []Rejection, error) {
	people, err := queryAll(ctx, q, func(r *sql.Rows) (p ClusterPerson, err error) {
		err = r.Scan(&p.ID, &p.Confirmed)
		return p, err
	}, "SELECT id, name IS NOT NULL OR "+userKnown("people")+" OR "+labelBlocked(core.BlockPerson, "people.id")+" FROM people ORDER BY id")
	if err != nil {
		return nil, nil, err
	}
	rejections, err := queryAll(ctx, q, func(r *sql.Rows) (x Rejection, err error) {
		err = r.Scan(&x.Face, &x.Person)
		return x, err
	}, "SELECT face_id, person_id FROM face_rejections")
	return people, rejections, err
}

// ClusterCursor identifies the snapshot retained by a clustering engine.
// A zero cursor, a model change or lost history requests the full reference.
type ClusterCursor struct {
	Model    string
	Revision int64
	Valid    bool
}

// ClusterSnapshot carries either every face or only faces changed since Cursor.
// People and rejections are always read together with the faces.
type ClusterSnapshot struct {
	Cursor     ClusterCursor
	Full       bool
	Faces      []ClusterFace
	Removed    []int64
	People     []ClusterPerson
	Rejections []Rejection
}

// ClusterSince reads changes from one snapshot. Blocks still permit recognition;
// their confirmation of a person is read even when no vector has changed.
func (s *Store) ClusterSince(ctx context.Context, model string, cursor ClusterCursor) (ClusterSnapshot, error) {
	var out ClusterSnapshot
	err := s.read(ctx, func(tx *sql.Tx) error {
		var revision, reset int64
		if err := tx.QueryRowContext(ctx, "SELECT value, reset_value FROM cluster_revision WHERE id = 1").Scan(&revision, &reset); err != nil {
			return err
		}
		out.Cursor = ClusterCursor{Model: model, Revision: revision, Valid: true}
		out.Full = !cursor.Valid || cursor.Model != model || cursor.Revision < reset || cursor.Revision > revision
		var err error
		if out.Full {
			out.Faces, out.People, out.Rejections, err = clusterData(ctx, tx, model)
			return err
		}
		// Keep the journal range outermost: face-ID ordering otherwise invites
		// a scan of every face instead of seeks for the changed ones.
		out.Faces, err = queryAll(ctx, tx, scanClusterFace, `SELECT `+clusterFaceColumns+`
			FROM cluster_faces d INDEXED BY cluster_faces_by_revision CROSS JOIN faces f CROSS JOIN assets a
			WHERE f.id = d.face_id AND a.id = f.asset_id AND d.revision > ? AND f.model = ? AND `+baseVisibleA+` ORDER BY f.id`, cursor.Revision, model)
		if err != nil {
			return err
		}
		out.Removed, err = queryAll(ctx, tx, func(r *sql.Rows) (id int64, err error) {
			err = r.Scan(&id)
			return id, err
		}, `SELECT d.face_id FROM cluster_faces d INDEXED BY cluster_faces_by_revision LEFT JOIN faces f ON f.id = d.face_id LEFT JOIN assets a ON a.id = f.asset_id
			WHERE d.revision > ? AND (f.id IS NULL OR f.model <> ? OR NOT (`+baseVisibleA+`)) ORDER BY d.face_id`, cursor.Revision, model)
		if err != nil {
			return err
		}
		out.People, out.Rejections, err = clusterCorrections(ctx, tx)
		return err
	})
	return out, err
}

// ClusterChanges is what one clustering run decided.
type ClusterChanges struct {
	Assign    map[int64]int64 // face -> the existing person it joins
	NewPeople [][]int64       // the faces of each new, unnamed person
	Merges    []Merge         // unnamed people found to be someone else
}

// Merge folds person From into person Into.
type Merge struct{ From, Into int64 }

// ApplyClusters saves a clustering run in one transaction. The run worked
// from a snapshot, so anything the user changed since wins: only faces still
// unassigned are placed, and only unnamed, unblocked people without
// user-placed faces, a relationship or being the user are merged away.
func (s *Store) ApplyClusters(ctx context.Context, c ClusterChanges) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		// Two faces in one photo (or one video frame) are never one person:
		// checked again here over every face, as the run saw only visible
		// photos and the user may have placed a face meanwhile.
		assign, err := tx.PrepareContext(ctx, `UPDATE faces SET person_id = ?1, assigned_by = 'auto'
			WHERE id = ?2 AND person_id IS NULL AND EXISTS (SELECT 1 FROM people WHERE id = ?1)
			AND NOT EXISTS (SELECT 1 FROM face_rejections WHERE face_id = ?2 AND person_id = ?1)
			AND NOT EXISTS (SELECT 1 FROM faces o JOIN faces me ON me.id = ?2
				WHERE o.person_id = ?1 AND o.asset_id = me.asset_id AND o.at_ms = me.at_ms)`)
		if err != nil {
			return err
		}
		defer assign.Close()
		for face, person := range c.Assign {
			if _, err := assign.ExecContext(ctx, person, face); err != nil {
				return err
			}
		}
		now := time.Now().Unix()
		for _, faces := range c.NewPeople {
			res, err := tx.ExecContext(ctx, "INSERT INTO people (created_at) VALUES (?)", now)
			if err != nil {
				return err
			}
			id, _ := res.LastInsertId()
			for _, face := range faces {
				if _, err := assign.ExecContext(ctx, id, face); err != nil {
					return err
				}
			}
		}
		for _, m := range c.Merges {
			var ok bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM people WHERE id = ?1 AND name IS NULL AND NOT `+userKnown("people")+`
					AND NOT EXISTS (SELECT 1 FROM faces WHERE person_id = ?1 AND assigned_by = 'user')
					AND NOT `+labelBlocked(core.BlockPerson, "?1")+`)
				AND EXISTS (SELECT 1 FROM people WHERE id = ?2)
				AND NOT EXISTS (SELECT 1 FROM face_rejections r JOIN faces f ON f.id = r.face_id
					WHERE (f.person_id = ?1 AND r.person_id = ?2)
					   OR (f.person_id = ?2 AND r.person_id = ?1))
				AND NOT EXISTS (SELECT 1 FROM faces a JOIN faces b ON b.asset_id = a.asset_id AND b.at_ms = a.at_ms
					WHERE a.person_id = ?1 AND b.person_id = ?2)`, m.From, m.Into).Scan(&ok)
			if err != nil {
				return err
			}
			if ok {
				if err := mergePeople(ctx, tx, m.From, m.Into, core.MergeKeepInto); err != nil {
					return err
				}
			}
		}
		return dropEmptyPeople(ctx, tx)
	})
}

// mergePeople moves everything of person from to person into and deletes
// from. into keeps its name and picture, or takes from's if it has none. If
// from was the user, into is now, without a relationship; else into keeps
// its relationship, or takes from's if it has none or keep says so.
func mergePeople(ctx context.Context, tx *sql.Tx, from, into int64, keep core.MergeKeep) error {
	var name, relation, label sql.NullString
	var me bool
	if err := tx.QueryRowContext(ctx, "SELECT name, is_me, relation, relation_label FROM people WHERE id = ?", from).
		Scan(&name, &me, &relation, &label); err != nil {
		return err
	}
	for _, q := range []string{
		"UPDATE faces SET person_id = ?2 WHERE person_id = ?1",
		`UPDATE albums SET rule_json = json_set(rule_json, '$.person', ?2)
			WHERE kind = 'smart' AND ` + rulePerson + ` = ?1`,
		`UPDATE people SET cover_face = (SELECT cover_face FROM people WHERE id = ?1)
			WHERE id = ?2 AND cover_face IS NULL`,
		`INSERT OR IGNORE INTO face_rejections (face_id, person_id)
			SELECT face_id, ?2 FROM face_rejections WHERE person_id = ?1`,
		// A face now in into can't also be rejected by it.
		"DELETE FROM face_rejections WHERE person_id = ?2 AND face_id IN (SELECT id FROM faces WHERE person_id = ?2)",
		`UPDATE blocks SET mode = 'photos' WHERE kind = 'person' AND target_id = ?2
			AND EXISTS (SELECT 1 FROM blocks WHERE kind = 'person' AND target_id = ?1 AND mode = 'photos')`,
		`UPDATE blocks SET target_id = ?2 WHERE kind = 'person' AND target_id = ?1
			AND NOT EXISTS (SELECT 1 FROM blocks WHERE kind = 'person' AND target_id = ?2)`,
		"DELETE FROM blocks WHERE kind = 'person' AND target_id = ?1",
		"DELETE FROM people WHERE id = ?1",
	} {
		if _, err := tx.ExecContext(ctx, q, from, into); err != nil {
			return err
		}
	}
	if name.Valid {
		if _, err := tx.ExecContext(ctx, "UPDATE people SET name = ? WHERE id = ? AND name IS NULL", name.String, into); err != nil {
			return err
		}
	}
	switch {
	case me: // from is gone, so the one Me can move
		_, err := tx.ExecContext(ctx, "UPDATE people SET is_me = 1, relation = NULL, relation_label = NULL WHERE id = ?", into)
		return err
	case relation.Valid:
		_, err := tx.ExecContext(ctx, `UPDATE people SET relation = ?, relation_label = ?
			WHERE id = ? AND is_me = 0 AND (relation IS NULL OR ?)`, relation, label, into, keep == core.MergeKeepFrom)
		return err
	}
	return nil
}

// userKnown is true when the user marked the people row (an SQL table
// alias) as themself or gave it a relationship.
func userKnown(people string) string {
	return "(" + people + ".is_me = 1 OR " + people + ".relation IS NOT NULL)"
}

// dropEmptyPeople deletes unnamed people without faces or saved references.
// Names, Me, relationships, album rules and rejections retain identities for
// future photos.
func dropEmptyPeople(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM people WHERE name IS NULL AND NOT `+userKnown("people")+`
		AND NOT EXISTS (SELECT 1 FROM faces WHERE person_id = people.id)
		AND NOT EXISTS (SELECT 1 FROM albums WHERE kind = 'smart' AND `+rulePerson+` = people.id)
		AND NOT EXISTS (SELECT 1 FROM face_rejections WHERE person_id = people.id)
		AND NOT `+labelBlocked(core.BlockPerson, "people.id"))
	return err
}
