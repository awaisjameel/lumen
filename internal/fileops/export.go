package fileops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"lumen/internal/core"
	"lumen/internal/media"
	"lumen/internal/parallel"
	"lumen/internal/store"
)

// CopyNames reserves destinations for one preview. Publication still checks
// the destination on disk immediately before writing.
type CopyNames struct {
	names   nameReservations
	folders map[string]bool
	known   func(context.Context, string) (bool, error)
}

// NewCopyNames optionally excludes destinations the library still owns.
func NewCopyNames(known func(context.Context, string) (bool, error)) *CopyNames {
	return &CopyNames{names: newNameReservations(), folders: map[string]bool{}, known: known}
}

// Reserve keeps a path already used by the preview, reporting a duplicate.
func (p *CopyNames) Reserve(path string) bool {
	return p.names.reserve(core.Fold(path))
}

// Take reserves the first free name, using the same suffixes as organise.
func (p *CopyNames) Take(ctx context.Context, dir, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !p.folders[dir] {
		if err := exportFolder(ctx, dir); err != nil {
			return "", err
		}
		p.folders[dir] = true
	}
	key := core.Fold(filepath.Join(dir, name))
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := p.names.first(key); n <= maxCollisions; n++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidate := filepath.Join(dir, stem+collisionSuffix(n)+ext)
		candidateKey := core.Fold(candidate)
		if p.names.used[candidateKey] {
			continue
		}
		if _, err := os.Lstat(candidate); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if p.known != nil {
			taken, err := p.known(ctx, candidate)
			if err != nil {
				return "", err
			}
			if taken {
				continue
			}
		}
		p.names.reserve(candidateKey)
		p.names.advance(key, n)
		return candidate, nil
	}
	return "", ErrExists
}

// ExportRunner publishes new copies from an adjacent temporary file. The
// journal records its digest before the no-replace rename, so a restart can
// distinguish a committed output from an unrelated file at the destination.
type ExportRunner struct {
	Store  *store.Store
	Render func(context.Context, core.ExportJob, io.Writer) error
	// Workers, when positive, is how many files a run publishes at once;
	// otherwise the drives and the memory decide (see pace).
	Workers int

	drives Drives // what each run starts from: the zero value, unless a test sets it
}

// Run publishes the pending items, several at once where the drives allow,
// and records each one's independent outcome. Every item keeps its own
// checkpoints, so items finish in any order.
func (r *ExportRunner) Run(ctx context.Context, batch int64) error {
	if err := r.Store.RequireExportBatch(ctx, batch); err != nil {
		return err
	}
	// A run cancelled while choosing still settles its items below.
	pace, err := r.pace(ctx, batch)
	if err != nil && ctx.Err() == nil {
		return err
	}
	left := unstarted{ids: map[int64]bool{}}
	err = parallel.Each(ctx, left.read(r.Store.PendingExports(context.WithoutCancel(ctx), batch)), pace.workers,
		func(work context.Context, job core.ExportJob) error {
			left.start(job.ID)
			return r.settle(work, job, pace.writing)
		})
	if ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
		return err
	}
	// Cancellation still records an outcome for every pending item: those
	// that started settled themselves, and the rest are cancelled here.
	return r.Store.CancelRemainingExports(context.WithoutCancel(ctx), batch, left.list(), left.last)
}

// settle publishes one item and records its outcome. The error is only for
// what stops the run: a failed copy is the item's outcome.
func (r *ExportRunner) settle(ctx context.Context, job core.ExportJob, writing writeTurn) error {
	err := r.one(ctx, job, writing)
	if err == nil {
		return nil // one settles published copies itself
	}
	var pending *pendingExportError
	if errors.As(err, &pending) {
		return err
	}
	state, message := core.ExportFailed, exportReason(err)
	if ctx.Err() != nil {
		state, message = core.ExportCancelled, ""
	}
	return r.Store.SetExportJob(context.WithoutCancel(ctx), job.ID, state, message, "", "")
}

// unstarted follows the items a run has read from its journal but not begun.
// Workers take items in journal order, but one may begin a later item before
// another begins an earlier one, so a cancelled run names both those never
// begun and the last one read.
type unstarted struct {
	mu   sync.Mutex
	ids  map[int64]bool
	last int64
}

func (u *unstarted) read(jobs iter.Seq2[core.ExportJob, error]) iter.Seq2[core.ExportJob, error] {
	return func(yield func(core.ExportJob, error) bool) {
		for job, err := range jobs {
			if err == nil {
				u.mu.Lock()
				u.ids[job.ID], u.last = true, job.ID
				u.mu.Unlock()
			}
			if !yield(job, err) {
				return
			}
		}
	}
}

func (u *unstarted) start(id int64) {
	u.mu.Lock()
	delete(u.ids, id)
	u.mu.Unlock()
}

func (u *unstarted) list() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Sorted(maps.Keys(u.ids))
}

func (r *ExportRunner) one(ctx context.Context, j core.ExportJob, writing writeTurn) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := r.Store.AssetFile(ctx, j.AssetID, false)
	if err != nil {
		return err
	}
	if !slices.Contains(f.Paths, j.From) {
		return store.ErrNotFound
	}
	if err := r.Store.ExportAllowed(ctx, j.AssetID, j.To); err != nil {
		return err
	}
	info, err := os.Lstat(j.From)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != j.Size || info.ModTime().UnixNano() != j.MTime {
		return ErrSourceChanged
	}
	if err := exportFolder(ctx, filepath.Dir(j.To)); err != nil {
		return err
	}
	// Where files are written one at a time, a converted copy is made in
	// memory first, so that others are converted while the drive is busy. Its
	// row is journaled only in its turn: until then nothing is on the drive.
	var converted *bytes.Buffer
	if writing != nil {
		converted = new(bytes.Buffer)
		if err := r.Render(ctx, j, &checkedWriter{ctx: ctx, out: converted}); err != nil {
			return err
		}
		if err := writing.take(ctx); err != nil {
			return err
		}
		defer writing.release()
		// The drive may have gone while the copy waited.
		if err := exportFolder(ctx, filepath.Dir(j.To)); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(j.To), ".lumen-export-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = tmp.Close() // Already closed before publication; close on failure too.
		if err := os.Remove(tmp.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			// Keep the writing/ready row and its owned path for recovery instead
			// of settling a failure that forgets an undeleted temporary copy.
			result = &pendingExportError{errors.Join(result, fmt.Errorf("remove export temporary copy: %w", err))}
		}
	}()
	if err := r.Store.SetExportJob(ctx, j.ID, core.ExportWriting, "", tmp.Name(), ""); err != nil {
		return err
	}
	digest, err := r.write(ctx, j, converted, tmp)
	if err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	after, err := os.Stat(j.From)
	if err != nil {
		return err
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return ErrSourceChanged
	}
	if err := r.Store.ExportAllowed(ctx, j.AssetID, j.To); err != nil {
		return err
	}
	if err := r.Store.SetExportJob(ctx, j.ID, core.ExportReady, "", tmp.Name(), digest); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := Move(tmp.Name(), j.To); err != nil {
		return err
	}
	if err := r.Store.SetExportJob(context.WithoutCancel(ctx), j.ID, core.ExportDone, "", "", digest); err != nil {
		return &pendingExportError{err}
	}
	return nil
}

// write writes the copy and returns its digest: the converted bytes when they
// are already made, else the original's bytes or the render as it is encoded.
func (r *ExportRunner) write(ctx context.Context, j core.ExportJob, converted *bytes.Buffer, out io.Writer) (string, error) {
	if converted != nil {
		digest, _, err := core.CopyDigest(ctx, out, converted)
		return digest, err
	}
	if j.Options.Format == core.ExportOriginal {
		in, err := core.OpenShared(j.From)
		if err != nil {
			return "", err
		}
		defer func() { _ = in.Close() }()
		digest, _, err := core.CopyDigest(ctx, out, in)
		return digest, err
	}
	hash := sha256.New()
	if err := r.Render(ctx, j, &checkedWriter{ctx: ctx, out: io.MultiWriter(out, hash)}); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// exportReason is why a copy was not made, as its row says it: one of the
// reasons the UI words itself, else the operating system's own message.
func exportReason(err error) string {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ReasonNotVisible
	case errors.Is(err, os.ErrNotExist):
		return ReasonMissing
	case errors.Is(err, ErrSourceChanged):
		return ReasonChanged
	case errors.Is(err, ErrDestinationFolder):
		return ReasonNotAFolder
	case errors.Is(err, ErrExists):
		return ReasonTaken
	case errors.Is(err, media.ErrUnsupported):
		return ReasonUnsupported
	}
	return reasonOf(err)
}

// Preserve the journal when settlement or temporary-file cleanup failed.
// Recovery checks committed bytes and removes only the recorded owned copy.
type pendingExportError struct{ error }

type checkedWriter struct {
	ctx context.Context
	out io.Writer
}

func (w *checkedWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.out.Write(p)
}

// Every existing parent must be a real directory; an export never follows
// a junction or symbolic link into a different destination.
func exportFolder(ctx context.Context, dir string) error {
	for current := dir; ; current = filepath.Dir(current) {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrDestinationFolder
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
	}
}

// Recover settles interrupted outputs by checking their recorded digest.
// At startup a zero batch tries every checkpoint, even if a drive is away.
func (r *ExportRunner) Recover(ctx context.Context, batch int64) error {
	var failed []error
	for j, err := range r.Store.InterruptedExports(ctx, batch) {
		if err != nil {
			return errors.Join(append(failed, err)...)
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failed, err)...)
		}
		if err := r.recoverOne(ctx, j); err != nil {
			failed = append(failed, fmt.Errorf("export job %d: %w", j.ID, err))
		}
	}
	return errors.Join(failed...)
}

func (r *ExportRunner) recoverOne(ctx context.Context, j core.ExportJob) error {
	// A missing destination only means no copy was published when the
	// folder is accessible. An unplugged drive still owns its checkpoint.
	if err := exportFolder(ctx, filepath.Dir(j.To)); err != nil {
		return err
	}
	state, message := core.ExportFailed, ReasonInterrupted
	if j.State == core.ExportReady {
		digest, err := exportDigest(ctx, j.To)
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrSourceChanged) {
			return err
		}
		if err == nil && digest == j.Digest {
			state, message = core.ExportDone, ""
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if j.Temp != "" && filepath.Dir(j.Temp) == filepath.Dir(j.To) && strings.HasPrefix(filepath.Base(j.Temp), ".lumen-export-") {
		if err := os.Remove(j.Temp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove interrupted export: %w", err)
		}
	}
	return r.Store.SetExportJob(context.WithoutCancel(ctx), j.ID, state, message, "", j.Digest)
}

func exportDigest(ctx context.Context, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", ErrSourceChanged
	}
	f, err := core.OpenShared(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	digest, _, err := core.FullDigest(ctx, f)
	return digest, err
}

// writeTurn admits one file at a time to a run's destination. A nil turn
// means files may be written at once.
type writeTurn chan struct{}

func (w writeTurn) take(ctx context.Context) error {
	select {
	case w <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w writeTurn) release() { <-w }

// exportPace is how many files a run works on at once, and the turn they take
// to be written where the destination takes one at a time.
type exportPace struct {
	workers int
	writing writeTurn
}

// pace suits a run to its drives. A copy waits on reading, hashing and
// flushing its bytes and on the antivirus scan, and a converted one on its
// encoder, so files overlap well where no drive seeks (see exportShare). A
// spinning disk, or a drive that does not say, takes one file at a time: as a
// source it keeps the whole run to that, and as a destination it does so for
// originals, which have nothing to prepare, while converted copies are
// prepared at once and written in turn.
func (r *ExportRunner) pace(ctx context.Context, batch int64) (exportPace, error) {
	if r.Workers > 0 {
		return exportPace{workers: r.Workers}, nil
	}
	one := exportPace{workers: 1}
	drives := r.drives
	pending, side := 0, 0
	originals, inTurn := false, false
	for job, err := range r.Store.PendingExports(ctx, batch) {
		if err != nil {
			return one, err
		}
		pending++
		if job.Options.Format == core.ExportOriginal {
			originals = true
		} else {
			side = max(side, job.Options.Side)
		}
		if quick, err := drives.Quick(ctx, filepath.Dir(job.From)); err != nil || !quick {
			return one, err
		}
		quick, err := drives.Quick(ctx, filepath.Dir(job.To))
		if err != nil {
			return one, err
		}
		inTurn = inTurn || !quick
		if inTurn && originals {
			return one, nil
		}
	}
	threads, err := r.Store.CPUThreads(ctx)
	if err != nil {
		return one, err
	}
	pace := exportPace{workers: exportShare(threads, pending, exportMemory(side, inTurn), core.PhysicalMemory())}
	if inTurn && pace.workers > 1 {
		pace.writing = make(writeTurn, 1)
	}
	return pace, nil
}

// exportMemory bounds what converting one file at side may hold at once: the
// decoded pixels, an adjusted copy and a video frame's conversion, each of
// four bytes a pixel. A copy made in memory to await its turn adds its
// encoded bytes, at most as many as its pixels, in a buffer that doubles as
// it grows. Originals (a zero side) need none.
func exportMemory(side int, inTurn bool) uint64 {
	images := uint64(3)
	if inTurn {
		images += 2
	}
	return images * 4 * uint64(side) * uint64(side)
}

// exportShare is how many of the pending files a run works on at once: as
// many as core.DriveWorkers gives the CPU budget, and for files that each
// need memory, what a quarter of the PC's allows. One file at a time is the
// least.
func exportShare(threads, pending int, each, memory uint64) int {
	workers := min(core.DriveWorkers(threads), pending)
	if each > 0 {
		workers = int(min(memory/4/each, uint64(workers)))
	}
	return max(workers, 1)
}
