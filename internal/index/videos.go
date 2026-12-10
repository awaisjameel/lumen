package index

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"lumen/internal/ai"
	"lumen/internal/core"
	"lumen/internal/media"
	"lumen/internal/store"
)

type videoModels struct {
	encoder *model[*ai.ImageEncoder]
	faces   *model[*ai.Faces]
}

func (m videoModels) releaseIdle() {
	if m.encoder != nil {
		m.encoder.releaseIdle()
	}
	if m.faces != nil {
		m.faces.releaseIdle()
	}
}

func (m videoModels) release() {
	if m.encoder != nil {
		m.encoder.release()
	}
	if m.faces != nil {
		m.faces.release()
	}
}

type videoResults struct {
	embeddings []store.EmbedResult
	faces      []store.FaceResult
}

func (ix *Indexer) videoStageReady(stage core.Stage) bool {
	if stage == core.StageEmbedding {
		return ix.search != nil && ix.videoEmbedRetry.ready(time.Now())
	}
	return ix.people != nil && ix.videoFaceRetry.ready(time.Now())
}

func finishVideoStage(ctx context.Context, stage core.Stage, backoff *stageBackoff, model releaser, attempted bool, err error) {
	if !attempted || ctx.Err() != nil {
		return
	}
	if err == nil {
		*backoff = stageBackoff{}
		return
	}
	delay := backoff.fail(time.Now())
	slog.Error("video stage can't run", "stage", stage, "err", err, "retry in", delay)
	model.release()
}

func (ix *Indexer) fetchVideos(ctx context.Context, n int) ([]store.JobItem, error) {
	ix.mu.Lock()
	focus := ix.focus
	ix.mu.Unlock()
	fetch := func(within *store.TimeRange) ([]store.JobItem, error) {
		var items []store.JobItem
		for _, stage := range []core.Stage{core.StageEmbedding, core.StageFaces} {
			if !ix.videoStageReady(stage) {
				continue
			}
			jobs, err := ix.store.PendingJobsKind(ctx, stage, core.KindVideo, within, n)
			if err != nil {
				return nil, err
			}
			items = append(items, jobs...)
		}
		slices.SortFunc(items, func(a, b store.JobItem) int {
			if taken := cmp.Compare(b.TakenAt, a.TakenAt); taken != 0 {
				return taken
			}
			return cmp.Compare(b.AssetID, a.AssetID)
		})
		items = slices.CompactFunc(items, func(a, b store.JobItem) bool { return a.AssetID == b.AssetID })
		return items[:min(n, len(items))], nil
	}
	if focus != nil {
		items, err := fetch(focus)
		if err != nil || len(items) > 0 {
			return items, err
		}
	}
	return fetch(nil)
}

func (ix *Indexer) doVideos(ctx context.Context, items []store.JobItem) ([]videoResults, error) {
	rs, err := ix.processVideos(ctx, items, ix.cache.Decoder.Frames)
	var serr storeError
	if errors.As(err, &serr) {
		return nil, err
	}
	// Model failures have their own backoff, so the shared worker can keep
	// draining the healthy stage without releasing its model.
	return rs, nil
}

type frameSampler func(context.Context, string, int, int, func(media.Frame) error) error

func (ix *Indexer) processVideos(ctx context.Context, items []store.JobItem, sample frameSampler) ([]videoResults, error) {
	ids := make([]int64, len(items))
	for i, j := range items {
		ids[i] = j.AssetID
	}
	var embed, face map[int64]bool
	if ix.videoStageReady(core.StageEmbedding) {
		var err error
		embed, err = ix.store.Unfinished(ctx, core.StageEmbedding, ids)
		if err != nil {
			return nil, storeError{fmt.Errorf("find unfinished video embeddings: %w", err)}
		}
	}
	if ix.videoStageReady(core.StageFaces) {
		var err error
		face, err = ix.store.Unfinished(ctx, core.StageFaces, ids)
		if err != nil {
			return nil, storeError{fmt.Errorf("find unfinished video faces: %w", err)}
		}
	}
	var batch *modelBatch // nil when the videos are not embedded
	var findingFaces bool
	var embedErr, faceErr error
	// A failed model is released once this batch has stopped using it.
	defer func() {
		finishVideoStage(ctx, core.StageEmbedding, &ix.videoEmbedRetry, ix.encoder, len(embed) > 0, embedErr)
		finishVideoStage(ctx, core.StageFaces, &ix.videoFaceRetry, ix.faces, len(face) > 0, faceErr)
	}()
	if ix.search != nil && len(embed) > 0 {
		embedErr = ix.search.Wait(ctx)
		if embedErr == nil {
			embedErr = ix.encoder.ready(ctx)
		}
		if embedErr == nil {
			batch = ix.imageBatch()
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if ix.people != nil && len(face) > 0 {
		faceErr = ix.faces.ready(ctx)
		findingFaces = faceErr == nil
	}
	var rs videoResults
	var videos []*videoEmbedding
	generation := uint64(0)
	if batch != nil {
		generation = ix.search.LabelsGeneration()
	}
	for _, j := range items {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var v *videoEmbedding
		var r *store.FaceResult
		if batch != nil && batch.err == nil && embed[j.AssetID] {
			v = &videoEmbedding{r: &store.EmbedResult{AssetID: j.AssetID, LabelsGeneration: generation}, tags: ix.search.Tags, mean: make([]float32, ix.search.Model().Dim)}
			videos = append(videos, v)
		}
		if findingFaces && faceErr == nil && face[j.AssetID] {
			r = &store.FaceResult{AssetID: j.AssetID}
		}
		if v == nil && r == nil {
			continue
		}
		if err := ix.analyseVideo(ctx, j, sample, batch, v, r); err != nil {
			faceErr = err
		}
		if v != nil {
			// The video's CPU threads are free again, so the model may run
			// (see modelBatch); a failure stays in batch.err.
			_ = batch.run(ctx)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if r != nil {
			rs.faces = append(rs.faces, *r)
		}
	}
	if batch != nil {
		if err := batch.flush(ctx); err != nil {
			embedErr = err
		}
		for _, v := range videos {
			v.finish()
			rs.embeddings = append(rs.embeddings, *v.r)
		}
	}
	if embedErr != nil {
		rs.embeddings = nil
	}
	if faceErr != nil {
		rs.faces = nil
	}
	ix.setAIState(func() {
		if embedErr != nil {
			ix.aiError = embedErr.Error()
		} else if batch != nil {
			ix.aiError = ""
			if batch.device != "" {
				ix.aiDevice = batch.device
			}
		}
		if faceErr != nil {
			ix.facesError = faceErr.Error()
		} else if findingFaces {
			ix.facesError = ""
		}
	})
	if len(rs.embeddings) == 0 && len(rs.faces) == 0 {
		return nil, errors.Join(embedErr, faceErr)
	}
	return []videoResults{rs}, errors.Join(embedErr, faceErr)
}

// analyseVideo samples one video's frames once for both of its stages: it
// queues them in batch for the image model, which runs after it returns, and
// finds their faces as they are decoded. The face models are this video's
// for as long as it is decoded, so a photo batch waits for at most one video;
// their turn is taken before the CPU threads, as modelBatch does. It returns
// the face models' failure, which stops faces for the rest of the batch.
func (ix *Indexer) analyseVideo(ctx context.Context, j store.JobItem, sample frameSampler, batch *modelBatch, v *videoEmbedding, r *store.FaceResult) (faceErr error) {
	var faces *ai.Faces
	if r != nil {
		var done func()
		faces, done, faceErr = ix.faces.acquire(ctx)
		defer done()
		if faceErr != nil {
			if v == nil || ctx.Err() != nil {
				return faceErr
			}
			r = nil // the frame vectors are still wanted
		}
	}
	ctx, release, err := ix.cpu.acquire(ctx, videoThreads(r != nil))
	if err != nil {
		return faceErr // cancelled: the caller stops
	}
	defer release()
	var decodeErr string
	func() {
		defer recoverInto(&decodeErr, j.Path)
		seen := map[int64]bool{}
		err := sample(ctx, j.Path, media.SampleCount(j.Duration), faceSide, func(f media.Frame) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if seen[f.At] {
				return nil
			}
			seen[f.At] = true
			if v != nil && batch.err == nil && v.r.Err == "" {
				px, err := media.ModelInputPixels(f.Image, ix.search.Model().ImageSize)
				if err != nil {
					v.r.Err = err.Error()
				} else {
					v.sampled++
					at := f.At
					_ = batch.add(ctx, px, func(vec []float32) { v.frame(at, vec) }) // Retained in batch.err for the stage's backoff.
				}
			}
			if r != nil && faceErr == nil && r.Err == "" {
				if err := findFaces(ctx, faces, f.Image, f.At, r); err != nil {
					if errors.Is(err, ai.ErrBadImage) {
						r.Err = err.Error()
					} else {
						faceErr = err
					}
				}
			}
			return ctx.Err()
		})
		if errors.Is(err, media.ErrUnsupported) {
			if v != nil {
				v.r.Skipped = true
			}
			if r != nil {
				r.Skipped = true
			}
		} else if err != nil {
			decodeErr = err.Error()
		}
		if len(seen) == 0 && r != nil {
			r.Skipped = true
		}
	}()
	if decodeErr != "" {
		if v != nil {
			v.r.Err = decodeErr
		}
		if r != nil {
			r.Err = decodeErr
		}
	}
	return faceErr
}

// videoThreads is the CPU budget analysing one video takes: FFmpeg decodes
// the next frames while the face models (on the CPU whenever the image model
// has the GPU) read the last one, on these threads (see cpuBudget). Sampled
// frames only wait for the image model, which runs between videos and takes
// its own threads when on the CPU.
func videoThreads(faces bool) int {
	if faces {
		return media.DecodeThreads + faceThreads
	}
	return media.DecodeThreads
}

func (ix *Indexer) saveVideos(ctx context.Context, batches []videoResults) error {
	for _, rs := range batches {
		if err := ix.saveEmbeddings(ctx, rs.embeddings); err != nil {
			return err
		}
		if len(rs.faces) > 0 {
			if err := ix.saveFaces(ctx, rs.faces); err != nil {
				return err
			}
		}
	}
	return nil
}
