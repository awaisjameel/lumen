package index

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"runtime/trace"
	"slices"
	"sync/atomic"
	"time"

	"lumen/internal/ai"
	"lumen/internal/core"
	"lumen/internal/media"
	"lumen/internal/parallel"
	"lumen/internal/search"
	"lumen/internal/store"
)

// stage describes one step of the pipeline for runStage.
type stage[R any] struct {
	name  core.Stage
	work  uint32          // its bit in Indexer.working
	batch int             // jobs fetched per round
	wake  chan struct{}   // nudged when new work may exist
	next  []chan struct{} // nudged after a save: the stages that wait for this one
	model releaser        // the model the stage runs, freed when idle or held; may be nil
	// changes is what a saved batch changes in the library, for the UI.
	changes core.Changes
	// unchanged, if set, reports a result that only records the new version
	// (see upgrade.go): a batch of nothing else changes nothing to show.
	unchanged func(R) bool
	// fail, if set, shows why the stage can't run ("" once it runs again).
	fail func(msg string)
	// process handles a batch. An error means the stage itself can't run
	// right now (e.g. the model won't load): nothing is saved and the batch
	// is retried later, with the model freed; a storeError (the database
	// failed) is retried soon, keeping it. Per-file failures go in the
	// results instead.
	process func(context.Context, []store.JobItem) ([]R, error)
	save    func(context.Context, []R) error
	fetch   func(context.Context, int) ([]store.JobItem, error)
}

// storeError is a process error from the database rather than the stage's
// model: nothing the AI state should show, and no reason to free the model.
type storeError struct{ error }

func (e storeError) Unwrap() error { return e.error }

// modelError is a model's failure while processing one file: it fails the
// whole batch (see stage.process), since every other file would fail too.
type modelError struct{ error }

func (e modelError) Unwrap() error { return e.error }

// saveAttempts is how many times a batch's results are saved before they are
// given up and the batch is fetched (and processed) again.
const saveAttempts = 3

// releaser frees a model (see model).
type releaser interface {
	releaseIdle()
	release()
}

// A stage that can't run (its model fails) tries again after stageRetry,
// doubling up to stageRetryMax. idlePoll is how often an idle stage looks
// for work it wasn't woken for.
const (
	stageRetry    = 30 * time.Second
	stageRetryMax = 10 * time.Minute
	idlePoll      = 30 * time.Second
)

// stageBackoff keeps a failed stage out of the queue until its next retry.
// Photo workers wait for it; the video coordinator can run the other stage.
type stageBackoff struct {
	retry time.Duration
	until time.Time
}

func (b *stageBackoff) ready(now time.Time) bool { return !now.Before(b.until) }

func (b *stageBackoff) fail(now time.Time) time.Duration {
	if b.retry == 0 {
		b.retry = stageRetry
	}
	delay := b.retry
	b.until = now.Add(delay)
	b.retry = min(2*delay, stageRetryMax)
	return delay
}

// runStage drains one stage's job queue: fetch a batch (what the user is
// looking at first, then newest first), process it, save the results in one
// transaction, repeat. With nothing to do it sleeps until woken. Batches are
// small so the UI sees results stream in and focus changes apply fast. It is
// at work (Indexer.working) from a batch it fetches until it runs out or fails.
func runStage[R any](ctx context.Context, ix *Indexer, s stage[R]) {
	var backoff stageBackoff
	processRegion := string(s.name) + ".process"
	defer ix.setWorking(s.work, false)
	for {
		if !ix.waitTurn(ctx, s.name, s.model) {
			return
		}
		fetch := s.fetch
		if fetch == nil {
			fetch = func(ctx context.Context, n int) ([]store.JobItem, error) { return ix.fetch(ctx, s.name, n) }
		}
		items, err := fetch(ctx, s.batch)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Error("fetch jobs", "stage", s.name, "err", err)
			sleep(ctx, retryDelay)
			continue
		}
		ix.setWorking(s.work, len(items) > 0)
		if len(items) == 0 {
			if s.model != nil {
				s.model.releaseIdle()
			}
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			case <-time.After(idlePoll):
			}
			continue
		}
		processing := trace.StartRegion(ctx, processRegion)
		results, err := s.process(ctx, items)
		processing.End()
		if ctx.Err() != nil {
			return // don't save half-cancelled work; it simply re-runs next time
		}
		var serr storeError
		if errors.As(err, &serr) {
			slog.Error("stage can't read the library", "stage", s.name, "err", err)
			sleep(ctx, retryDelay)
			continue
		}
		if err != nil {
			if len(results) > 0 && saveResults(ctx, s, results) {
				ix.markChanged(s.changes)
			}
			delay := backoff.fail(time.Now())
			slog.Error("stage can't run", "stage", s.name, "err", err, "retry in", delay)
			if s.model != nil {
				s.model.release() // a model that failed is loaded afresh next time
			}
			if s.fail != nil {
				s.fail(err.Error())
			}
			ix.setWorking(s.work, false)
			sleep(ctx, delay)
			continue
		}
		if !saveResults(ctx, s, results) {
			continue // fetched and processed again
		}
		if backoff.retry != 0 {
			backoff = stageBackoff{}
			if s.fail != nil {
				s.fail("")
			}
		}
		if s.unchanged == nil || !all(results, s.unchanged) {
			ix.markChanged(s.changes)
		}
		for _, ch := range s.next {
			nudge(ch)
		}
	}
}

// saveResults saves a processed batch, retrying a failed save a few times
// before giving the results up: processing them again costs far more.
func saveResults[R any](ctx context.Context, s stage[R], results []R) bool {
	for attempt := 1; ; attempt++ {
		err := s.save(ctx, results)
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		slog.Error("save results", "stage", s.name, "attempt", attempt, "err", err)
		sleep(ctx, retryDelay)
		if attempt == saveAttempts {
			return false
		}
	}
}

// eachItem turns a per-file function into a batch processor that runs it on
// a pool of workers. On shutdown it only finishes the files already started.
func eachItem[R any](workers int, fn func(context.Context, store.JobItem) R) func(context.Context, []store.JobItem) ([]R, error) {
	return func(ctx context.Context, items []store.JobItem) ([]R, error) {
		results := make([]R, len(items))
		parallel.For(ctx, len(items), workers, func(i int) { results[i] = fn(ctx, items[i]) })
		return results, nil
	}
}

// all reports whether f holds for every one of rs.
func all[R any](rs []R, f func(R) bool) bool {
	for _, r := range rs {
		if !f(r) {
			return false
		}
	}
	return true
}

func (ix *Indexer) fetch(ctx context.Context, stage core.Stage, n int) ([]store.JobItem, error) {
	if stage == core.StageFaces {
		// Photos the thumbnail stage decoded for faces go first, before
		// they are dropped.
		if ids := ix.pixels.ids(); len(ids) > 0 {
			items, err := ix.store.PendingJobsOf(ctx, stage, ids[:min(len(ids), n)])
			if err != nil || len(items) > 0 {
				return items, err
			}
		}
		if items, err := ix.faceBlockJobs(ctx, n); err != nil || len(items) > 0 {
			return items, err
		}
	}
	ix.mu.Lock()
	focus := ix.focus
	ix.mu.Unlock()
	if focus != nil {
		items, err := ix.pendingJobs(ctx, stage, focus, n)
		if err != nil || len(items) > 0 {
			return items, err
		}
	}
	return ix.pendingJobs(ctx, stage, nil, n)
}

func (ix *Indexer) pendingJobs(ctx context.Context, stage core.Stage, within *store.TimeRange, n int) ([]store.JobItem, error) {
	if stage == core.StageEmbedding || stage == core.StageFaces {
		return ix.store.PendingJobsKind(ctx, stage, core.KindPhoto, within, n)
	}
	return ix.store.PendingJobs(ctx, stage, within, n)
}

func (ix *Indexer) doMetadata(ctx context.Context, j store.JobItem) (r store.MetadataResult) {
	r.AssetID = j.AssetID
	defer recoverInto(&r.Err, j.Path)
	if j.Prior != "" && metadataStand(j) {
		r.Unchanged = true
		return r
	}
	m, err := ix.cache.Decoder.Metadata(ctx, j.Path, j.Kind)
	if errors.Is(err, media.ErrUnsupported) {
		r.Skipped = true
		return r
	}
	if err != nil {
		r.Err = err.Error()
		return r
	}
	if !m.TakenAt.IsZero() {
		r.TakenAt = core.WallClock(m.TakenAt)
	}
	r.RejectedModified = m.RejectedModified
	if !m.Modified.IsZero() {
		r.Modified = core.WallClock(m.Modified)
	}
	r.Width, r.Height, r.Orientation, r.Camera, r.Lat, r.Lon = m.Width, m.Height, m.Orientation, m.Camera, m.Lat, m.Lon
	r.Duration, r.VideoCodec, r.AudioCodec = m.Duration, m.VideoCodec, m.AudioCodec
	return r
}

// thumbnailWorkers is how many files the thumbnail stage may decode at once:
// as many as the CPU budget can grow to (libvips runs one thread per file).
// Those over the budget, which the stage shares with the others, wait.
var thumbnailWorkers = core.MaxCPUThreads()

// doThumbnails makes a batch's thumbnails. Photos the faces stage will want
// next are decoded at faceSide and kept for it (see decoded), with the
// thumbnails made from those pixels.
func (ix *Indexer) doThumbnails(ctx context.Context, items []store.JobItem) ([]store.ThumbResult, error) {
	keep := ix.keepForFaces(ctx, items)
	return eachItem(thumbnailWorkers, func(ctx context.Context, j store.JobItem) store.ThumbResult {
		ctx, release, err := ix.cpu.acquire(ctx, decodeSlots(j.Kind))
		if err != nil {
			return store.ThumbResult{AssetID: j.AssetID, Err: err.Error()} // cancelled: not saved
		}
		defer release()
		return ix.doThumbnail(ctx, j, keep[j.AssetID])
	})(ctx, items)
}

// decodeSlots is the CPU budget one file's decoding takes: a photo's libvips
// runs one thread, a video's FFmpeg media.DecodeThreads.
func decodeSlots(kind core.Kind) int {
	if kind == core.KindVideo {
		return media.DecodeThreads
	}
	return 1
}

// keepForFaces returns the photos of items whose faces are still to find,
// while the faces stage can run.
func (ix *Indexer) keepForFaces(ctx context.Context, items []store.JobItem) map[int64]bool {
	ix.mu.Lock()
	off := ix.people == nil || ix.facesError != "" || ix.held(core.StageFaces)
	ix.mu.Unlock()
	if off {
		return nil
	}
	var ids []int64
	for _, j := range items {
		if j.Kind == core.KindPhoto {
			ids = append(ids, j.AssetID)
		}
	}
	keep, err := ix.store.Unfinished(ctx, core.StageFaces, ids)
	if err != nil {
		slog.Error("find photos waiting for faces", "err", err)
		return nil
	}
	return keep
}

func (ix *Indexer) doThumbnail(ctx context.Context, j store.JobItem, keep bool) (r store.ThumbResult) {
	r.AssetID = j.AssetID
	defer recoverInto(&r.Err, j.Path)
	if j.Prior != "" && thumbnailsStand(ctx, j) {
		r.Unchanged = true
		return r
	}
	var t media.Thumbs
	var err error
	var decoded, shared media.Image
	if keep {
		if finish := ix.pixels.reserve(j.AssetID, j.Orientation); finish != nil {
			defer func() { finish(shared) }()
			im, decodeErr := ix.cache.Decoder.Decode(ctx, j.Path, j.Kind, j.Orientation, faceSide)
			if decodeErr == nil {
				t, err = media.ThumbsFromImage(im)
				if err == nil {
					decoded = im
				}
			}
		}
	}
	if t.Large == nil {
		// Not kept, or that failed: the usual way, whose result or error
		// is the file's.
		t, err = ix.cache.Decoder.Thumbnail(ctx, j.Path, j.Kind, j.Orientation)
	}
	switch {
	case errors.Is(err, media.ErrUnsupported):
		r.Skipped = true
		return r
	case err != nil:
		r.Err = err.Error()
		return r
	}
	if err := ix.cache.Write(j.AssetID, t); err != nil {
		r.Err = "write thumbnail: " + err.Error()
		return r
	}
	shared = decoded
	r.PHash = &t.PHash
	return r
}

// embedWorkers is how many photos have their image model input (read from
// the thumbnail) prepared at once.
const embedWorkers = 4

// modelInput is the image model's input for an asset: its 1024 px thumbnail,
// made if missing, cut to side. The thumbnail cache's size cap may evict the
// file between making it and reading it (the asset looked finished when it
// was chosen, then a retried job made it wanted again). Rechecking the job
// under the cache's lock would put a database call under a file lock, so the
// reader recovers instead: a read that finds the file gone makes it again and
// reads once more. read is media.ModelInput; tests replace it.
func modelInput(ctx context.Context, cache *media.Cache, id int64, orig media.Original, side int,
	read func(path string, side int) ([]byte, error)) ([]byte, error) {
	defer trace.StartRegion(ctx, "index.thumbnail_model_input").End()
	path := cache.Path(id, core.ThumbLarge)
	var err error
	for attempt := range 2 {
		if err = cache.Ensure(ctx, id, core.ThumbLarge, orig); err != nil {
			if errors.Is(err, media.ErrUnsupported) {
				return nil, err
			}
			return nil, fmt.Errorf("thumbnail: %w", err)
		}
		var px []byte
		if px, err = read(path, side); err == nil {
			return px, nil
		}
		if _, serr := os.Stat(path); attempt == 1 || !errors.Is(serr, fs.ErrNotExist) {
			break
		}
	}
	return nil, err
}

// doEmbeddings embeds and tags photos from their upright 1024 px thumbnails,
// rebuilt first if missing. The video coordinator batches sampled frames separately.
func (ix *Indexer) doEmbeddings(ctx context.Context, items []store.JobItem) ([]store.EmbedResult, error) {
	if err := ix.search.Wait(ctx); err != nil {
		return nil, fmt.Errorf("search engine: %w", err)
	}
	side := ix.search.Model().ImageSize
	results := make([]store.EmbedResult, len(items))
	inputs := make([][]byte, len(items))
	parallel.For(ctx, len(items), embedWorkers, func(i int) {
		j := items[i]
		r := &results[i]
		r.AssetID = j.AssetID
		defer recoverInto(&r.Err, j.Path)
		if j.Kind != core.KindPhoto {
			return
		}
		ctx, release, err := ix.cpu.acquire(ctx, 1)
		if err != nil {
			return // cancelled: nothing is saved
		}
		defer release()
		orig := media.Original{Path: j.Path, Kind: j.Kind, Orientation: j.Orientation}
		px, err := modelInput(ctx, ix.cache, j.AssetID, orig, side, media.ModelInput)
		switch {
		case errors.Is(err, media.ErrUnsupported):
			r.Skipped = true
			return
		case err != nil:
			r.Err = err.Error()
			return
		}
		inputs[i] = px
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// The generation is read before any tag is chosen, so a vocabulary that
	// changes during the runs is caught when the batch is committed.
	generation := ix.search.LabelsGeneration()
	b := ix.imageBatch()
	for i, in := range inputs {
		r := &results[i]
		r.LabelsGeneration = generation
		if in == nil {
			continue
		}
		if err := b.add(ctx, in, func(v []float32) {
			if v == nil {
				r.Err = errNoVector
				return
			}
			r.Vec, r.Scale = search.Quantize(v)
			r.Tags = ix.search.Tags(v)
		}); err != nil {
			return nil, err
		}
	}
	if err := b.flush(ctx); err != nil {
		return nil, err
	}
	ix.noteImageDevice(b)
	return results, nil
}

// errNoVector is the per-file error for an input the image model made no
// usable vector of.
const errNoVector = "the image model gave no usable result"

// imageEncoder is the model input contract, also implemented by batch test fakes.
type imageEncoder interface {
	CPUThreads() int // checked at each run: a model that fails on the GPU moves to the CPU
	Device() ai.Device
	Encode([][]byte) ([][]float32, error)
}

// modelBatch gathers image model inputs from any number of files and runs
// the model on them a full batch at a time, handing each vector to the
// input's owner. A run takes the shared model's turn only while it runs, so a
// stage preparing inputs (a video's frames, decoding) never keeps another
// stage's ready batch from the model, and the two stages' runs take turns.
//
// A run takes the model's turn before any CPU threads it needs. Call run and
// flush holding none: work holding threads that waited for the turn, while
// the turn's holder waited for threads, would wait forever.
type modelBatch struct {
	size   int // images per run: the model's fixed batch (ai.Model.Batch)
	turn   func(context.Context) (imageEncoder, func(), error)
	cpu    *cpuBudget // where a run on the CPU takes its threads
	inputs [][]byte
	owners []func(vec []float32) // vec is nil where the model made no usable one
	err    error                 // the model failed: the stage can't run
	device ai.Device             // where the last run ran; empty before one
}

// imageBatch gathers inputs for the shared image model.
func (ix *Indexer) imageBatch() *modelBatch {
	return &modelBatch{size: ix.search.Model().Batch, cpu: ix.cpu, turn: func(ctx context.Context) (imageEncoder, func(), error) {
		return ix.encoder.acquire(ctx)
	}}
}

// noteImageDevice shows where the image model last ran: it may have moved to
// the CPU.
func (ix *Indexer) noteImageDevice(b *modelBatch) {
	if b.device != "" {
		ix.setAIState(func() { ix.aiDevice = b.device })
	}
}

// add queues one input for owner. It never runs the model, so work holding
// CPU threads may call it.
func (b *modelBatch) add(ctx context.Context, px []byte, owner func(vec []float32)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.err != nil {
		return b.err
	}
	b.inputs, b.owners = append(b.inputs, px), append(b.owners, owner)
	return nil
}

// run runs the model on each full batch waiting.
func (b *modelBatch) run(ctx context.Context) error {
	for len(b.inputs) >= b.size {
		if err := b.runFirst(ctx, b.size); err != nil {
			return err
		}
	}
	return b.err
}

// flush runs the model on every input waiting, a short batch last.
func (b *modelBatch) flush(ctx context.Context) error {
	if err := b.run(ctx); err != nil {
		return err
	}
	if len(b.inputs) == 0 {
		return ctx.Err()
	}
	return b.runFirst(ctx, len(b.inputs))
}

// runFirst runs the model on the first n inputs waiting.
func (b *modelBatch) runFirst(ctx context.Context, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.err != nil {
		return b.err
	}
	vecs, err := b.encode(ctx, b.inputs[:n])
	switch {
	case ctx.Err() != nil:
		return ctx.Err() // cancelled waiting for the model or the CPU: the model is fine
	case err != nil:
		b.err = err
		return err
	}
	for k, owner := range b.owners[:n] {
		owner(vecs[k])
	}
	b.inputs = slices.Delete(b.inputs, 0, n)
	b.owners = slices.Delete(b.owners, 0, n)
	return nil
}

// encode runs the model once, in its turn. On the CPU the run takes its
// threads from the budget, unless the work calling it holds some already (see
// cpuBudget); on the GPU it takes none. A model that won't load fails as
// itself; a failed run is the batch's.
func (b *modelBatch) encode(ctx context.Context, inputs [][]byte) ([][]float32, error) {
	enc, done, err := b.turn(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if n := enc.CPUThreads(); n > 0 {
		_, release, err := b.cpu.acquire(ctx, n)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	defer trace.StartRegion(ctx, "index.encode_image_batch").End()
	vecs, err := enc.Encode(inputs)
	b.device = enc.Device()
	if err != nil {
		return nil, fmt.Errorf("embed image batch: %w", err)
	}
	return vecs, nil
}

// videoEmbedding collects one video's frame vectors as the model makes them.
type videoEmbedding struct {
	r       *store.EmbedResult
	tags    func(vec []float32) []store.TagScore // search.Engine.Tags
	mean    []float32
	sampled int // frames sent to the model
}

// frame keeps one sampled moment searchable, unless the video already failed
// or the model made nothing of that frame (it alone is left out).
func (v *videoEmbedding) frame(at int64, vec []float32) {
	if vec == nil || v.r.Err != "" || v.r.Skipped {
		return
	}
	q, scale := search.Quantize(vec)
	v.r.Frames = append(v.r.Frames, store.FrameEmbedding{At: at, Vec: q, Scale: scale})
	for d, x := range vec {
		v.mean[d] += x
	}
	v.r.Tags = search.BestTags(v.r.Tags, v.tags(vec)) // the best of its frames' tags
}

// finish stores the normalised mean of the frames as the asset's vector.
func (v *videoEmbedding) finish() {
	switch {
	case v.r.Err != "" || v.r.Skipped:
		v.r.Frames, v.r.Tags = nil, nil
	case v.sampled == 0:
		v.r.Skipped = true // no picture to look at
	case !ai.Normalise(v.mean):
		v.r.Frames, v.r.Tags, v.r.Err = nil, nil, errNoVector
	default:
		v.r.Vec, v.r.Scale = search.Quantize(v.mean)
	}
}

// saveEmbeddings stores a batch, then makes it searchable.
func (ix *Indexer) saveEmbeddings(ctx context.Context, rs []store.EmbedResult) error {
	if len(rs) == 0 {
		return nil
	}
	return ix.search.Commit(rs[0].LabelsGeneration, rs, func(rs []store.EmbedResult) error {
		return ix.store.SaveEmbeddingVersions(ctx, ix.search.Model().Version, ix.version[core.StageEmbedding], rs)
	})
}

// Face finding. Photos are decoded at faceSide for it: the detector sees the
// whole photo at 640 px, which finds faces down to a few percent of the
// frame, and at faceSide nearly all of them are big enough to recognise
// (Phase 3 measured 99.7% at 40 px or more on a folder of group photos).
const (
	faceSide     = 2048
	faceMinScore = 0.8 // detection confidence to keep a face
	faceMinSide  = 40  // px at faceSide; smaller faces are too blurry to recognise
	faceWorkers  = 4
	faceThreads  = 2 // CPU threads per face model run
)

// doFaces finds, aligns and recognises the faces in a batch of photos,
// except where those found before an upgrade stand (see facesStanding).
func (ix *Indexer) doFaces(ctx context.Context, items []store.JobItem) ([]store.FaceResult, error) {
	stand, err := ix.facesStanding(ctx, items)
	if err != nil {
		return nil, storeError{err}
	}
	results := make([]store.FaceResult, len(items))
	var run []int
	for i, j := range items {
		results[i].AssetID = j.AssetID
		if stand[j.AssetID] {
			results[i].Unchanged = true
			ix.pixels.take(j.AssetID, j.Orientation) // if the thumbnail stage kept it, it isn't wanted
		} else {
			run = append(run, i)
		}
	}
	if len(run) == 0 {
		return results, nil // without loading the models
	}
	faces, done, err := ix.faces.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	var failed atomic.Pointer[modelError] // the models failed: the batch can't be done
	parallel.For(ctx, len(run), faceWorkers, func(k int) {
		j := items[run[k]]
		r := &results[run[k]]
		defer recoverInto(&r.Err, j.Path)
		// A bad image is this file's problem; any other failure of the
		// models is every file's.
		modelErr := func(err error) error {
			if err == nil {
				return nil
			}
			if errors.Is(err, ai.ErrBadImage) {
				return err
			}
			return modelError{err}
		}
		// Decoding takes one thread, then the face models faceThreads: they
		// run on the CPU whenever the image model has the GPU.
		ctx, release, err := ix.cpu.acquire(ctx, faceThreads)
		if err != nil {
			return // cancelled: nothing is saved
		}
		defer release()
		im, ok := ix.pixels.take(j.AssetID, j.Orientation)
		if !ok {
			im, err = ix.cache.Decoder.Decode(ctx, j.Path, j.Kind, j.Orientation, faceSide)
		}
		if err == nil {
			err = modelErr(findFaces(ctx, faces, im, 0, r))
		}
		var merr modelError
		switch {
		case errors.As(err, &merr):
			failed.Store(&merr)
		case errors.Is(err, media.ErrUnsupported):
			r.Skipped = true
		case err != nil:
			r.Err = err.Error()
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if merr := failed.Load(); merr != nil {
		return nil, merr.error
	}
	return results, nil
}

func findFaces(ctx context.Context, faces *ai.Faces, im media.Image, at int64, r *store.FaceResult) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	found, err := faces.Detect(im.Pix, im.W, im.H, faceMinScore)
	if err != nil {
		return fmt.Errorf("detect faces: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	found = slices.DeleteFunc(found, func(f ai.Face) bool { return min(f.W, f.H) < faceMinSide })
	ids, err := faces.Embed(ctx, im.Pix, im.W, im.H, found)
	if err != nil {
		return fmt.Errorf("embed faces: %w", err)
	}
	w, h := float64(im.W), float64(im.H)
	for k, f := range found {
		if ids[k].Vec != nil {
			r.Faces = append(r.Faces, store.DetectedFace{
				Frame: at, X: float32(f.X / w), Y: float32(f.Y / h), W: float32(f.W / w), H: float32(f.H / h),
				Score: f.Score, Sharpness: ids[k].Sharpness, Yaw: f.Yaw(), Vec: ids[k].Vec,
			})
		}
	}
	return nil
}

// saveFaces stores a batch, then lets the people engine group them.
func (ix *Indexer) saveFaces(ctx context.Context, rs []store.FaceResult) error {
	if err := ix.store.SaveFaceVersions(ctx, ix.people.Model().Version, ix.version[core.StageFaces], rs); err != nil {
		return err
	}
	if !all(rs, facesUnchanged) {
		ix.people.Nudge()
	}
	return nil
}

func facesUnchanged(r store.FaceResult) bool { return r.Unchanged }

// recoverInto turns a panic in a decoder (corrupt files find bugs) into a
// per-file error instead of taking the whole app down.
func recoverInto(errMsg *string, path string) {
	if p := recover(); p != nil {
		slog.Error("panic while processing file", "path", path, "panic", p)
		*errMsg = fmt.Sprint("internal error: ", p)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
