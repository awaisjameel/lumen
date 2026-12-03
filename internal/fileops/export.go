package fileops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"lumen/internal/core"
	"lumen/internal/media"
	"lumen/internal/store"
)

// CopyNames reserves destinations for one preview. Publication still checks
// the destination on disk immediately before writing.
type CopyNames struct {
	reserved map[string]bool
	next     map[string]int
	folders  map[string]bool
	known    func(context.Context, string) (bool, error)
}

// NewCopyNames optionally excludes destinations the library still owns.
func NewCopyNames(known func(context.Context, string) (bool, error)) *CopyNames {
	return &CopyNames{reserved: map[string]bool{}, next: map[string]int{}, folders: map[string]bool{}, known: known}
}

// Reserve keeps a path already used by the preview, reporting a duplicate.
func (p *CopyNames) Reserve(path string) bool {
	key := core.Fold(path)
	if p.reserved[key] {
		return false
	}
	p.reserved[key] = true
	return true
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
	for n := max(p.next[key], 1); n <= maxCollisions; n++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidate := filepath.Join(dir, stem+collisionSuffix(n)+ext)
		if p.reserved[core.Fold(candidate)] {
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
		p.Reserve(candidate)
		p.next[key] = n + 1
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
}

// Run publishes each pending item and records its independent outcome.
func (r *ExportRunner) Run(ctx context.Context, batch int64) error {
	if err := r.Store.RequireExportBatch(ctx, batch); err != nil {
		return err
	}
	// Cancellation still records an outcome for every pending item.
	for job, err := range r.Store.PendingExports(context.WithoutCancel(ctx), batch) {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return r.Store.CancelRemainingExports(context.WithoutCancel(ctx), batch, job.ID)
		}
		state := core.ExportDone
		err = r.one(ctx, job)
		if err != nil {
			var pending *pendingExportError
			if errors.As(err, &pending) {
				return err
			}
			state = core.ExportFailed
			if ctx.Err() != nil {
				state = core.ExportCancelled
			}
		}
		message := ""
		if state == core.ExportFailed {
			message = exportReason(err)
		}
		// one settles published copies itself. An unsuccessful item still
		// receives an outcome when the batch was cancelled.
		if state != core.ExportDone {
			if err := r.Store.SetExportJob(context.WithoutCancel(ctx), job.ID, state, message, "", ""); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *ExportRunner) one(ctx context.Context, j core.ExportJob) (result error) {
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
	digest, err := r.write(ctx, j, tmp)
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

func (r *ExportRunner) write(ctx context.Context, j core.ExportJob, out io.Writer) (string, error) {
	hash := sha256.New()
	writer := &checkedWriter{ctx: ctx, out: io.MultiWriter(out, hash)}
	if j.Options.Format == core.ExportOriginal {
		in, err := core.OpenShared(j.From)
		if err != nil {
			return "", err
		}
		defer func() { _ = in.Close() }()
		if _, err := io.Copy(writer, in); err != nil {
			return "", err
		}
	} else if err := r.Render(ctx, j, writer); err != nil {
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
