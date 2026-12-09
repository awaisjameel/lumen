package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"lumen/internal/core"
	"lumen/internal/places"
)

// JobItem is one asset waiting for a stage, with what a worker needs to run it.
type JobItem struct {
	AssetID     int64
	Path        string
	Kind        core.Kind
	Ext         string
	Orientation int
	Duration    int64
	TakenAt     int64
	Width       int // as stored (0 if not known yet): upgrade rules judge by size
	Height      int
	// Prior is the version that made the output this job would replace,
	// when an upgrade put the finished job back in the queue: the stage may
	// keep that output where it would come out the same. "" otherwise.
	Prior string
}

// TimeRange limits a job query to assets taken in [From, To) (wall-clock seconds).
type TimeRange struct{ From, To int64 }

// waitsFor lists the stages each stage needs finished first: thumbnails
// need the orientation from metadata, the image model reads the thumbnail,
// and faces need both (the orientation to decode upright, the thumbnail to be
// shown cut out of). Every earlier stage is listed, not just the previous
// one, so a re-run of metadata holds back everything after it.
//
// Text is read from the original photo, but only once the embedding says the
// photo is a screenshot or a document, so it waits for that too.
var waitsFor = map[core.Stage][]core.Stage{
	core.StageThumbnail: {core.StageMetadata},
	core.StageEmbedding: {core.StageMetadata, core.StageThumbnail},
	core.StageFaces:     {core.StageMetadata, core.StageThumbnail},
	core.StageOCR:       {core.StageMetadata, core.StageThumbnail, core.StageEmbedding},
}

// queuedStages is every stage that has jobs: core.Stages, and the OCR stage,
// which only some photos have.
var queuedStages = append(slices.Clone(core.Stages), core.StageOCR)

var initialJobValues, initialJobArgs = func() (string, []any) {
	args := make([]any, 0, 2*len(core.Stages))
	for _, stage := range core.Stages {
		status := core.JobPending
		if len(waitsFor[stage]) > 0 {
			status = core.JobWaiting
		}
		args = append(args, stage, status)
	}
	return "(?, ?)" + strings.Repeat(", (?, ?)", len(core.Stages)-1), args
}()

// seedAssetJobs starts the regular stages for newly inserted assets. Read the
// final capture time so that another copy discovered in this batch can improve it.
func seedAssetJobs(ctx context.Context, tx *sql.Tx, assets []int64, now int64) error {
	if len(assets) == 0 {
		return nil
	}
	list, err := json.Marshal(assets)
	if err != nil {
		return err
	}
	args := append(slices.Clone(initialJobArgs), now, string(list))
	_, err = tx.ExecContext(ctx, `WITH initial(stage, status) AS (VALUES `+initialJobValues+`)
		INSERT INTO asset_jobs (asset_id, stage, status, updated_at, taken_at, kind)
		SELECT a.id, initial.stage, initial.status, ?, a.taken_at, a.kind
		FROM json_each(?) ids CROSS JOIN assets a ON a.id = ids.value CROSS JOIN initial`, args...)
	return err
}

// unfinished is the SQL list of statuses of a job still to do.
const unfinished = "('pending', 'waiting')"

// heldBack is true for a job of asset_jobs (the outer table) whose earlier
// stages (waitsFor) are not all finished, NULL for a stage with none.
var heldBack = func() string {
	var b strings.Builder
	b.WriteString("CASE asset_jobs.stage")
	for _, st := range queuedStages {
		before := waitsFor[st]
		if len(before) == 0 {
			continue
		}
		fmt.Fprintf(&b, " WHEN '%s' THEN EXISTS (SELECT 1 FROM asset_jobs p WHERE p.asset_id = asset_jobs.asset_id"+
			" AND p.status IN %s AND p.stage IN ('%s'))", st, unfinished, strings.Join(stageNames(before), "', '"))
	}
	return b.String() + " END"
}()

func stageNames(stages []core.Stage) []string {
	names := make([]string, len(stages))
	for i, st := range stages {
		names[i] = string(st)
	}
	return names
}

// settleSQL, completed with a condition on asset_jobs, makes the unfinished
// jobs it selects 'waiting' while an earlier stage they need is unfinished
// and 'pending' once none is, so asset_jobs_pending holds only jobs a worker
// can run. Every change to a job's status is followed by it. Metadata jobs
// (heldBack is NULL) and jobs already right are left alone.
var settleSQL = `UPDATE asset_jobs SET status = CASE WHEN ` + heldBack + ` THEN 'waiting' ELSE 'pending' END
	WHERE status IN ` + unfinished + ` AND (status = 'waiting') != (` + heldBack + `) AND `

func settle(ctx context.Context, tx *sql.Tx, where string, args ...any) error {
	_, err := tx.ExecContext(ctx, settleSQL+where, args...)
	return err
}

// laterStages is the reverse of waitsFor, in queue order.
var laterStages = func() map[core.Stage][]core.Stage {
	m := make(map[core.Stage][]core.Stage)
	for _, stage := range queuedStages {
		for _, earlier := range waitsFor[stage] {
			m[earlier] = append(m[earlier], stage)
		}
	}
	return m
}()

// resetJobsSQL discards progress for jobs whose inputs have changed. Its
// callers settle them against the queue once the new input is recorded.
const resetJobsSQL = `UPDATE asset_jobs SET status = 'pending', error = NULL, attempts = 0,
	updated_at = ?1, prior_version = NULL WHERE `

const terminalOutcomes = "('error', 'skipped')"

var countedJobsFrom = ` FROM asset_jobs j JOIN assets a ON a.id = j.asset_id WHERE ` + visibleA + ` AND j.status IN `

var recountJobCountsSQL = `DELETE FROM job_counts;
	INSERT INTO job_counts(stage, kind, status, n)
	SELECT j.stage, j.kind, 'pending', count(*)` + countedJobsFrom + unfinished + ` GROUP BY j.stage, j.kind
	UNION ALL SELECT '', '', j.status, count(DISTINCT j.asset_id)` + countedJobsFrom + terminalOutcomes + ` GROUP BY j.status;`

// MaxAttempts is how many times in a row a job may fail before it is left
// failed until its stage's version changes.
const MaxAttempts = 3

// primaryFile selects the file a job or the media routes read for asset a:
// the first one registered, so every caller agrees on it.
const primaryFile = "(SELECT min(id) FROM files WHERE asset_id = a.id)"

// PendingJobs returns up to limit assets waiting for stage, newest first. With
// a range, only assets inside it are returned; the indexer uses that to do
// whatever the user is looking at first. An asset with an earlier stage still
// unfinished is left for later (its job is waiting; the check here only
// guards against a status left unsettled). The asset_jobs_pending index gives the order,
// whatever statistics the planner has: sorting the whole backlog for every
// batch cost a third of a second at 300,000 photos.
func (s *Store) PendingJobs(ctx context.Context, stage core.Stage, within *TimeRange, limit int) ([]JobItem, error) {
	q, args := pendingJobsQuery(stage, within, limit)
	return queryAll(ctx, s.r, scanJob, q, args...)
}

// PendingJobsKind selects runnable jobs of one media kind in queue order.
func (s *Store) PendingJobsKind(ctx context.Context, stage core.Stage, kind core.Kind, within *TimeRange, limit int) ([]JobItem, error) {
	q, args := pendingJobsKindQuery(stage, kind, within, limit)
	return queryAll(ctx, s.r, scanJob, q, args...)
}

func pendingJobsKindQuery(stage core.Stage, kind core.Kind, within *TimeRange, limit int) (q string, args []any) {
	q, args = runnableQuery("asset_jobs j INDEXED BY asset_jobs_pending_kind", nil, stage)
	q += " AND j.kind = ?"
	args = append(args, kind)
	if within != nil {
		q += " AND j.taken_at >= ? AND j.taken_at < ?"
		args = append(args, within.From, within.To)
	}
	q += " ORDER BY j.taken_at DESC, j.asset_id DESC LIMIT ?"
	return q, append(args, limit)
}

func pendingJobsQuery(stage core.Stage, within *TimeRange, limit int) (q string, args []any) {
	q, args = runnableQuery("asset_jobs j INDEXED BY asset_jobs_pending", nil, stage)
	if within != nil {
		q += " AND j.taken_at >= ? AND j.taken_at < ?"
		args = append(args, within.From, within.To)
	}
	q += " ORDER BY j.taken_at DESC, j.asset_id DESC LIMIT ?"
	return q, append(args, limit)
}

// scanJob reads a JobItem as runnableQuery selects it.
func scanJob(r *sql.Rows) (j JobItem, err error) {
	err = r.Scan(&j.AssetID, &j.Path, &j.Kind, &j.Ext, &j.Orientation, &j.Duration, &j.Prior, &j.TakenAt, &j.Width, &j.Height)
	return j, err
}

// runnableQuery selects the jobs of stage a worker can run, as JobItems,
// from the tables in from (which name the jobs j), with args for from.
func runnableQuery(from string, fromArgs []any, stage core.Stage) (q string, args []any) {
	q = `SELECT a.id, f.path, a.kind, a.ext, a.orientation, COALESCE(a.duration_ms, 0), COALESCE(j.prior_version, ''), j.taken_at,
			COALESCE(a.width, 0), COALESCE(a.height, 0)
		FROM ` + from + `
		JOIN assets a ON a.id = j.asset_id
		JOIN files f ON f.id = ` + primaryFile + `
		WHERE j.stage = ? AND j.status = 'pending' AND a.` + present
	args = append(slices.Clip(fromArgs), stage)
	if before := waitsFor[stage]; len(before) > 0 {
		q += ` AND NOT EXISTS (SELECT 1 FROM asset_jobs p
			WHERE p.asset_id = j.asset_id AND p.status IN ` + unfinished + ` AND p.stage IN (` + placeholders(len(before)) + `))`
		for _, st := range before {
			args = append(args, st)
		}
	}
	return q, args
}

// PendingJobsOf returns the assets among ids whose job for stage can run now
// (see PendingJobs), newest first.
func (s *Store) PendingJobsOf(ctx context.Context, stage core.Stage, ids []int64) ([]JobItem, error) {
	if len(ids) == 0 {
		return []JobItem{}, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	// CROSS JOIN: look each one up by key, rather than walk the stage's queue.
	q, args := runnableQuery("json_each(?) ids CROSS JOIN asset_jobs j ON j.asset_id = ids.value", []any{string(list)}, stage)
	return queryAll(ctx, s.r, scanJob, q+" ORDER BY j.taken_at DESC, j.asset_id DESC", args...)
}

// Unfinished returns which of ids still have stage to do (pending or waiting).
func (s *Store) Unfinished(ctx context.Context, stage core.Stage, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := queryAll(ctx, s.r, func(r *sql.Rows) (id int64, err error) {
		err = r.Scan(&id)
		return id, err
	}, `SELECT j.asset_id FROM json_each(?) ids CROSS JOIN asset_jobs j ON j.asset_id = ids.value
		WHERE j.stage = ? AND j.status IN `+unfinished, string(list), stage)
	for _, id := range rows {
		out[id] = true
	}
	return out, err
}

// placeholders returns n comma-separated SQL parameters.
func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// RetryFailed puts failed jobs of a source's assets back in the queue, for
// jobs that have not yet failed MaxAttempts times: a scan just found their
// files readable, so a passing cause (an unplugged drive, a locked file) may
// be gone. It returns how many jobs were requeued.
func (s *Store) RetryFailed(ctx context.Context, sourceID int64) (n int64, err error) {
	const ofSource = "asset_id IN (SELECT asset_id FROM files WHERE source_id = ?)"
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE asset_jobs SET status = 'pending', error = NULL, updated_at = ?
			WHERE status = 'error' AND attempts < ? AND `+ofSource, time.Now().Unix(), MaxAttempts, sourceID)
		if err != nil {
			return err
		}
		if n, _ = res.RowsAffected(); n == 0 {
			return nil
		}
		return settle(ctx, tx, ofSource, sourceID)
	})
	return n, err
}

// MetadataResult is the outcome of the metadata stage for one asset.
type MetadataResult struct {
	AssetID          int64
	TakenAt          int64 // 0 uses the scanner's guess, restoring it if EXIF no longer supplies a date
	RejectedModified bool  // recheck the file-time guess if EXIF supplied an invalid save date
	Modified         int64 // when the file says it was last saved: replaces an older-looking guess from the file's time; 0 = unknown
	Width            int
	Height           int
	Orientation      int
	Camera           string
	Lat, Lon         *float64
	Duration         int64
	VideoCodec       string
	AudioCodec       string
	Err              string
	Skipped          bool
	// Unchanged: the metadata read at the job's prior version stands (see
	// index.metadataStand); only the new version is recorded.
	Unchanged bool
}

// ThumbResult is the outcome of the thumbnail stage for one asset.
type ThumbResult struct {
	AssetID int64
	PHash   *uint64
	Err     string
	Skipped bool // the format isn't supported by this build yet
	// Unchanged: the thumbnails made at the job's prior version stand (see
	// JobItem.Prior); nothing but the version is saved.
	Unchanged bool
}

// RequeueOutdated puts back in the queue every finished job whose stage now
// has a different version (a better decoder, an upgraded model). Every job
// records the version that ran it, so only that stage re-runs; other stages
// and all user edits are untouched. A job that had succeeded keeps that
// version as its prior_version (JobItem.Prior), for the stage to check
// whether its output would change. It returns how many jobs were requeued.
func (s *Store) RequeueOutdated(ctx context.Context, versions map[core.Stage]string) (total int64, err error) {
	kinds := make(map[core.Stage]StageVersion, len(versions))
	for stage, version := range versions {
		kinds[stage] = oneVersion(version)
	}
	return s.RequeueVersions(ctx, kinds)
}

// StageVersion versions each media kind and optionally adopts an unchanged legacy photo version.
type StageVersion struct {
	Photo       string
	Video       string
	LegacyPhoto string
}

// oneVersion is the StageVersion of a stage that versions photos and videos alike.
func oneVersion(version string) StageVersion {
	return StageVersion{Photo: version, Video: version}
}

// RequeueVersions retries outdated work without rerunning unchanged legacy photos.
func (s *Store) RequeueVersions(ctx context.Context, versions map[core.Stage]StageVersion) (total int64, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		for stage, version := range versions {
			if version.LegacyPhoto != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE asset_jobs SET model_version = ?
					WHERE stage = ? AND status NOT IN `+unfinished+` AND model_version = ?
					AND asset_id IN (SELECT id FROM assets WHERE kind = 'photo')`,
					version.Photo, stage, version.LegacyPhoto); err != nil {
					return err
				}
			}
			res, err := tx.ExecContext(ctx, `UPDATE asset_jobs SET status = 'pending', error = NULL, attempts = 0, updated_at = ?,
					prior_version = CASE WHEN status = 'done' THEN model_version END
				WHERE stage = ? AND status NOT IN `+unfinished+` AND COALESCE(model_version, '') !=
					CASE (SELECT kind FROM assets WHERE id = asset_jobs.asset_id) WHEN 'video' THEN ? ELSE ? END`,
				time.Now().Unix(), stage, version.Video, version.Photo)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			total += n
		}
		if total == 0 {
			return nil
		}
		return settle(ctx, tx, "1")
	})
	return total, err
}

// Metadata date rules read the underlying metadata even while a correction is
// active. Both effective and retained values therefore use exactly one rule.
const metadataTakenAtSQL = `CASE WHEN ?1 != 0 THEN ?1
	WHEN ?15 != '' THEN
		CASE WHEN ?12 != 0 AND ?15 = 'file' AND ?12 < ?14 THEN ?12 ELSE ?14 END
	WHEN ?12 != 0 AND COALESCE(original_date_from, date_from) = 'file'
		AND ?12 < COALESCE(original_taken_at, taken_at) THEN ?12
	ELSE COALESCE(original_taken_at, taken_at) END`

const metadataDateFromSQL = `CASE WHEN ?1 != 0 THEN 'exif'
	WHEN ?15 != '' THEN ?15
	ELSE COALESCE(original_date_from, date_from) END`

// SaveMetadata stores a batch of metadata results and closes their jobs,
// recording the version that produced them.
func (s *Store) SaveMetadata(ctx context.Context, version string, rs []MetadataResult) error {
	if len(rs) == 0 {
		return nil
	}
	cities := make([]places.City, len(rs))
	for i, r := range rs {
		if r.Err == "" && !r.Skipped && !r.Unchanged && r.Lat != nil && r.Lon != nil {
			var err error
			cities[i], _, err = places.Lookup(*r.Lat, *r.Lon)
			if err != nil {
				return err
			}
		}
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := time.Now().Unix()
		guesses, err := metadataDateGuesses(ctx, tx, rs)
		if err != nil {
			return err
		}
		// Without a capture date, the time the file says it was saved beats
		// the file system's when it is older (copies are newer), but never a
		// date in the file's name.
		upd, err := tx.PrepareContext(ctx, `UPDATE assets SET
				taken_at = CASE WHEN date_from = 'user' THEN taken_at ELSE `+metadataTakenAtSQL+` END,
				date_from = CASE WHEN date_from = 'user' THEN date_from ELSE `+metadataDateFromSQL+` END,
				original_taken_at = CASE WHEN date_from = 'user' THEN `+metadataTakenAtSQL+` END,
				original_date_from = CASE WHEN date_from = 'user' THEN `+metadataDateFromSQL+` END,
				width = NULLIF(?2, 0), height = NULLIF(?3, 0), orientation = ?4,
				camera = NULLIF(?5, ''),
				lat = CASE WHEN location_corrected = 1 THEN lat ELSE ?6 END,
				lon = CASE WHEN location_corrected = 1 THEN lon ELSE ?7 END,
				place_id = CASE WHEN location_corrected = 1 THEN place_id ELSE ?13 END,
				original_lat = CASE WHEN location_corrected = 1 THEN ?6 END,
				original_lon = CASE WHEN location_corrected = 1 THEN ?7 END,
				original_place_id = CASE WHEN location_corrected = 1 THEN ?13 END, place_checked = 1,
				duration_ms = NULLIF(?8, 0), video_codec = NULLIF(?9, ''), audio_codec = NULLIF(?10, '')
			WHERE id = ?11`)
		if err != nil {
			return err
		}
		defer upd.Close()
		// Thumbnails, embeddings and faces made with another orientation are
		// sideways: redo them in full (unless they are still to do anyway, with
		// no output to keep). The job is settled below, with the metadata job.
		afterMetadata := laterStages[core.StageMetadata]
		redo, err := tx.PrepareContext(ctx, resetJobsSQL+`asset_id = ?2 AND (status NOT IN `+unfinished+` OR prior_version IS NOT NULL)
			AND (SELECT orientation FROM assets WHERE id = ?2) != ?3
			AND stage IN (`+placeholders(len(afterMetadata))+`)`) // ?4 on, as SQLite numbers them after ?3
		if err != nil {
			return err
		}
		defer redo.Close()
		outcomes := make([]jobOutcome, 0, len(rs))
		for i, r := range rs {
			if r.Err == "" && !r.Skipped && !r.Unchanged {
				if err := savePlace(ctx, tx, cities[i]); err != nil {
					return err
				}
				var placeID any
				if cities[i].ID != 0 {
					placeID = cities[i].ID
				}
				args := []any{now, r.AssetID, max(r.Orientation, 1)}
				for _, st := range afterMetadata {
					args = append(args, st)
				}
				if _, err := redo.ExecContext(ctx, args...); err != nil {
					return err
				}
				if _, err := upd.ExecContext(ctx, r.TakenAt, r.Width, r.Height, max(r.Orientation, 1),
					r.Camera, r.Lat, r.Lon, r.Duration, r.VideoCodec, r.AudioCodec, r.AssetID, r.Modified, placeID,
					guesses[r.AssetID].takenAt, guesses[r.AssetID].from); err != nil {
					return err
				}
			}
			outcomes = append(outcomes, jobOutcome{r.AssetID, r.Err, r.Skipped})
		}
		return closeJobs(ctx, tx, core.StageMetadata, oneVersion(version), now, outcomes)
	})
}

type dateGuess struct {
	takenAt int64
	from    core.DateSource
}

// metadataDateGuesses restores the scanner's best guess across remaining copies
// when a re-read rejects a capture date or the EXIF save date used as a file time.
func metadataDateGuesses(ctx context.Context, tx *sql.Tx, rs []MetadataResult) (map[int64]dateGuess, error) {
	guesses := make(map[int64]dateGuess)
	ids := make(map[int64]bool)
	for _, r := range rs {
		if r.TakenAt == 0 && r.Err == "" && !r.Skipped && !r.Unchanged {
			ids[r.AssetID] = r.RejectedModified
		}
	}
	if len(ids) == 0 {
		return guesses, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.id, f.path, f.mtime
		FROM json_each(?) ids CROSS JOIN assets a ON a.id = CAST(ids.key AS INTEGER)
		JOIN files f ON f.asset_id = a.id
		WHERE COALESCE(a.original_date_from, a.date_from) = 'exif'
		   OR (ids.value AND COALESCE(a.original_date_from, a.date_from) = 'file') ORDER BY f.id`, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, mtime int64
		var path string
		if err := rows.Scan(&id, &path, &mtime); err != nil {
			return nil, err
		}
		at, from := core.GuessDate(filepath.Base(path), time.Unix(0, mtime))
		if old, ok := guesses[id]; !ok || (old.from == core.DateFromFile && (from == core.DateFromFilename || at < old.takenAt)) {
			guesses[id] = dateGuess{takenAt: at, from: from}
		}
	}
	return guesses, rows.Err()
}

// SaveThumbnails records a batch of finished thumbnails and closes their
// jobs. An Unchanged result only records the version. New thumbnails of an
// asset already analysed (an upgrade made them afresh) put its image analysis
// back in the queue: embeddings, faces and text were made from the old pixels.
func (s *Store) SaveThumbnails(ctx context.Context, version string, rs []ThumbResult) error {
	if len(rs) == 0 {
		return nil
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := time.Now().Unix()
		upd, err := tx.PrepareContext(ctx, "UPDATE assets SET phash = ?, thumb_version = thumb_version + 1 WHERE id = ?")
		if err != nil {
			return err
		}
		defer upd.Close()
		rebuilt := make([]int64, 0, len(rs))
		outcomes := make([]jobOutcome, 0, len(rs))
		for _, r := range rs {
			outcomes = append(outcomes, jobOutcome{r.AssetID, r.Err, r.Skipped})
			if r.Err != "" || r.Skipped || r.Unchanged {
				continue
			}
			var ph any
			if r.PHash != nil {
				ph = int64(*r.PHash) // SQLite integers are signed; the bits are what matter
			}
			if _, err := upd.ExecContext(ctx, ph, r.AssetID); err != nil {
				return err
			}
			rebuilt = append(rebuilt, r.AssetID)
		}
		// Reset finished dependants together, then settle them when the
		// thumbnail jobs close. Unfinished work keeps its retry state.
		if len(rebuilt) > 0 {
			list, err := json.Marshal(rebuilt)
			if err != nil {
				return err
			}
			stages := laterStages[core.StageThumbnail]
			args := make([]any, 0, 2+len(stages))
			args = append(args, now, string(list))
			for _, stage := range stages {
				args = append(args, stage)
			}
			if _, err := tx.ExecContext(ctx, resetJobsSQL+`asset_id IN (SELECT value FROM json_each(?2))
				AND stage IN (`+placeholders(len(stages))+`) AND status NOT IN `+unfinished, args...); err != nil {
				return err
			}
		}
		return closeJobs(ctx, tx, core.StageThumbnail, oneVersion(version), now, outcomes)
	})
}

// jobOutcome is how one asset's run of a stage ended, for closeJobs.
type jobOutcome struct {
	assetID int64
	err     string
	skipped bool
}

// closedJob is what a save's outcomes for one asset leave on its job, in the
// order they were reported: the last outcome stands, and its attempts count
// Errors failures in a row, from zero when an earlier outcome succeeded
// (Restart) and from the stored count otherwise.
type closedJob struct {
	Asset   int64          `json:"a"`
	Status  core.JobStatus `json:"s"`
	Error   string         `json:"e"`
	Restart bool           `json:"r"`
	Errors  int            `json:"n"`
}

// closeJobsSQL records closedJob outcomes (?1) at their kind's version (?2
// for photos, ?3 for videos), seeking each asset's job of stage ?5 by key.
const closeJobsSQL = `UPDATE asset_jobs SET status = json_extract(o.value, '$.s'),
	model_version = CASE (SELECT kind FROM assets WHERE id = asset_jobs.asset_id) WHEN 'video' THEN ?3 ELSE ?2 END,
	error = NULLIF(json_extract(o.value, '$.e'), ''), updated_at = ?4, prior_version = NULL,
	attempts = CASE WHEN json_extract(o.value, '$.s') = 'error'
		THEN CASE WHEN json_extract(o.value, '$.r') THEN 0 ELSE attempts END + json_extract(o.value, '$.n') ELSE 0 END
	FROM json_each(?1) o WHERE asset_jobs.asset_id = json_extract(o.value, '$.a') AND asset_jobs.stage = ?5`

// closeJobs closes a save's jobs of stage at version in its transaction: one
// statement records every outcome, then one settles the assets' later stages
// (see settleSQL). An asset reported more than once ends as if each outcome
// had closed the job in turn. Call it once the save's other writes are done,
// so the jobs it releases see them.
//
// Only the later stages can change: they are the jobs that wait for this one,
// and the only ones a save resets. Naming them with the assets keeps the
// settle to index seeks instead of a walk through the whole unfinished queue.
func closeJobs(ctx context.Context, tx *sql.Tx, stage core.Stage, version StageVersion, now int64, outcomes []jobOutcome) error {
	if len(outcomes) == 0 {
		return nil
	}
	closed := make([]closedJob, 0, len(outcomes))
	at := make(map[int64]int, len(outcomes))
	for _, o := range outcomes {
		i, seen := at[o.assetID]
		if !seen {
			i = len(closed)
			at[o.assetID] = i
			closed = append(closed, closedJob{Asset: o.assetID})
		}
		c := &closed[i]
		c.Status, c.Error = jobStatus(o.err, o.skipped), o.err
		if c.Status == core.JobError {
			c.Errors++
		} else {
			c.Restart, c.Errors = true, 0
		}
	}
	list, err := json.Marshal(closed)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, closeJobsSQL, string(list), version.Photo, version.Video, now, stage); err != nil {
		return err
	}
	if where, args := closedJobsLater(stage, string(list)); where != "" {
		return settle(ctx, tx, where, args...)
	}
	return nil
}

// closedJobsLater is the condition on asset_jobs, for settleSQL, that selects
// the jobs of stage's later stages for the assets of a closedJob list, or ""
// when no stage waits for stage.
func closedJobsLater(stage core.Stage, list string) (where string, args []any) {
	later := laterStages[stage]
	if len(later) == 0 {
		return "", nil
	}
	args = make([]any, 0, 1+len(later))
	args = append(args, list)
	for _, st := range later {
		args = append(args, st)
	}
	return "asset_id IN (SELECT json_extract(value, '$.a') FROM json_each(?)) AND stage IN (" + placeholders(len(later)) + ")", args
}

func jobStatus(errMsg string, skipped bool) core.JobStatus {
	switch {
	case errMsg != "":
		return core.JobError
	case skipped:
		return core.JobSkipped
	}
	return core.JobDone
}

// CountPending returns how many visible assets still wait for any of the
// stages, so a search can say its results may grow.
func (s *Store) CountPending(ctx context.Context, stages ...core.Stage) (int, error) {
	if len(stages) == 0 {
		return 0, nil
	}
	list, err := json.Marshal(stages)
	if err != nil {
		return 0, err
	}
	var n int
	// One stage has at most one job per asset, so its kept count is exact.
	// With several active stages, deduplicate before checking asset visibility so
	// a photo waiting for more than one stage needs only one visibility check.
	err = s.r.QueryRowContext(ctx, `WITH active AS (
		SELECT stage, sum(n) AS n FROM job_counts
		WHERE status = 'pending' AND n > 0 AND stage IN (SELECT value FROM json_each(?))
		GROUP BY stage
	) SELECT CASE WHEN count(*) <= 1 THEN COALESCE(sum(n), 0) ELSE (
		SELECT count(*) FROM (
			SELECT DISTINCT asset_id FROM asset_jobs
			WHERE status IN `+unfinished+` AND stage IN (SELECT stage FROM active)
		) j CROSS JOIN assets a ON a.id = j.asset_id WHERE `+visibleA+`
	) END FROM active`, string(list)).Scan(&n)
	return n, err
}

// QueueCounts is what the job queue holds for the visible assets.
type QueueCounts struct {
	Pending map[core.Stage]int // jobs still to do per stage, photos and videos
	Videos  map[core.Stage]int // of Pending, the jobs on videos
	Failed  int                // files with a stage that failed
	Skipped int                // files with a stage this PC can't run
}

// JobCounts returns how many visible jobs are still to do per stage, and of
// them on videos (a stage of its own for the AI), and how many files failed
// or were skipped (a file is counted once, however many of
// its stages did: the UI says how many files couldn't be read). Hidden
// assets keep being indexed, but their jobs must not appear in the UI's
// progress counts.
func (s *Store) JobCounts(ctx context.Context) (QueueCounts, error) {
	return jobCounts(ctx, s.r)
}

func jobCounts(ctx context.Context, db querier) (QueueCounts, error) {
	rows, err := db.QueryContext(ctx, "SELECT stage, kind, status, n FROM job_counts WHERE n > 0")
	if err != nil {
		return QueueCounts{}, err
	}
	defer rows.Close()
	c := QueueCounts{Pending: map[core.Stage]int{}, Videos: map[core.Stage]int{}}
	for rows.Next() {
		var stage core.Stage
		var kind core.Kind
		var status core.JobStatus
		var n int
		if err := rows.Scan(&stage, &kind, &status, &n); err != nil {
			return QueueCounts{}, err
		}
		switch status {
		case core.JobPending, core.JobWaiting:
			c.Pending[stage] += n
			if kind == core.KindVideo {
				c.Videos[stage] += n
			}
		case core.JobSkipped:
			c.Skipped += n
		case core.JobError:
			c.Failed += n
		case core.JobDone: // not selected
		}
	}
	return c, rows.Err()
}

// failureExamples is how many files Failures lists for each reason.
const failureExamples = 3

// failedJob is a failed job of a visible asset, as Failures reads it.
type failedJob struct {
	assetID   int64
	stage     core.Stage
	path, msg string // the file the job read (primaryFile), and what it failed with
}

// Failures says why the visible files counted as failed (JobCounts) couldn't
// be read, by reason, the commonest first. A file is counted once, by the
// first stage that failed on it: the later ones fail for the same cause.
func (s *Store) Failures(ctx context.Context) ([]core.FailureGroup, error) {
	jobs, err := queryAll(ctx, s.r, func(r *sql.Rows) (j failedJob, err error) {
		err = r.Scan(&j.assetID, &j.stage, &j.msg, &j.path)
		return j, err
	}, `SELECT j.asset_id, j.stage, COALESCE(j.error, ''), COALESCE(f.path, '')
		FROM asset_jobs j JOIN assets a ON a.id = j.asset_id
		LEFT JOIN files f ON f.id = `+primaryFile+`
		WHERE j.status = 'error' AND `+visibleA)
	if err != nil {
		return nil, err
	}
	first := map[int64]failedJob{}
	for _, j := range jobs {
		if f, ok := first[j.assetID]; !ok || slices.Index(queuedStages, j.stage) < slices.Index(queuedStages, f.stage) {
			first[j.assetID] = j
		}
	}
	files := slices.SortedFunc(maps.Values(first), func(a, b failedJob) int { return strings.Compare(a.path, b.path) })
	var groups []core.FailureGroup
	for _, f := range files {
		reason := core.FailReasonOf(f.msg)
		i := slices.IndexFunc(groups, func(g core.FailureGroup) bool { return g.Reason == reason })
		if i < 0 {
			i = len(groups)
			groups = append(groups, core.FailureGroup{Reason: reason, Files: []core.FailedFile{}})
		}
		g := &groups[i]
		g.Count++
		if len(g.Files) < failureExamples {
			msg := strings.ReplaceAll(f.msg, f.path, filepath.Base(f.path)) // the name says enough
			g.Files = append(g.Files, core.FailedFile{Path: f.path, Error: msg})
		}
	}
	slices.SortStableFunc(groups, func(a, b core.FailureGroup) int { return cmp.Compare(b.Count, a.Count) })
	return groups, nil
}

// CPUThreads is how many CPU threads indexing may keep busy: the user's
// choice, held to what this machine has (a library moved from a bigger one
// keeps working), or core.DefaultCPUThreads if they made none.
func (s *Store) CPUThreads(ctx context.Context) (int, error) {
	n, err := s.Int(ctx, core.SettingCPUThreads, 0)
	if n < 1 {
		return core.DefaultCPUThreads(), err
	}
	return min(n, core.MaxCPUThreads()), err
}

// SetCPUThreads stores how many CPU threads indexing may keep busy, held to
// 1..core.MaxCPUThreads, and returns the value stored.
func (s *Store) SetCPUThreads(ctx context.Context, n int) (int, error) {
	n = min(max(n, 1), core.MaxCPUThreads())
	return n, s.SetInt(ctx, core.SettingCPUThreads, n)
}
