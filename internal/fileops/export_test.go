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
	"testing"
	"time"

	"lumen/internal/core"
	"lumen/internal/media"
	"lumen/internal/store"
)

func exportFixture(t *testing.T) (library, core.ExportJob, *ExportRunner) {
	t.Helper()
	l := newLibrary(t)
	id := l.add("a.jpg", "original bytes", day(2025, time.June, 1))
	info, err := os.Stat(l.path("a.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	job := core.ExportJob{AssetID: id, From: l.path("a.jpg"), To: filepath.Join(t.TempDir(), "copy.jpg"), Size: info.Size(), MTime: info.ModTime().UnixNano(), Options: core.ExportOptions{Format: core.ExportOriginal, Frame: -1}}
	batch, err := l.st.SaveExportPlan(l.ctx, []core.ExportJob{job})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := l.st.ExportJobs(l.ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	return l, jobs[0], &ExportRunner{Store: l.st}
}

func TestExportPreservesOriginalAndRefusesDestinationReplacement(t *testing.T) {
	l, job, runner := exportFixture(t)
	if err := runner.Run(l.ctx, job.Batch); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{job.From, job.To} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "original bytes" {
			t.Fatalf("copy at %s: %q %v", path, data, err)
		}
	}
	jobs, err := l.st.ExportJobs(l.ctx, job.Batch)
	if err != nil || jobs[0].State != core.ExportDone {
		t.Fatalf("outcome: %+v %v", jobs, err)
	}
	l2, second, other := exportFixture(t)
	l2.write(second.To, "keep this")
	if err := other.Run(l2.ctx, second.Batch); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(second.To)
	if err != nil || string(data) != "keep this" {
		t.Fatal("destination overwritten")
	}
	jobs, err = l2.st.ExportJobs(l2.ctx, second.Batch)
	if err != nil || jobs[0].State != core.ExportFailed || jobs[0].Error != ReasonTaken {
		t.Fatalf("collision outcome: %+v %v", jobs, err)
	}
}

func TestAnExportsFailureIsAReasonTheUIWordsOrTheSystemsOwnMessage(t *testing.T) {
	denied := &os.PathError{Op: "open", Path: `C:\private\a.jpg`, Err: os.ErrPermission}
	for _, c := range []struct {
		err  error
		want string
	}{
		{store.ErrNotFound, ReasonNotVisible},
		{fmt.Errorf("stat: %w", os.ErrNotExist), ReasonMissing},
		{ErrSourceChanged, ReasonChanged},
		{ErrDestinationFolder, ReasonNotAFolder},
		{fmt.Errorf("%w: copy.jpg", ErrExists), ReasonTaken},
		{fmt.Errorf("render: %w", media.ErrUnsupported), ReasonUnsupported},
		{denied, os.ErrPermission.Error()}, // without the path: the row names the file
	} {
		if got := exportReason(c.err); got != c.want {
			t.Errorf("reason of %v = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestExportCancellationAndPrivacyRevocationDoNotPublish(t *testing.T) {
	l, job, runner := exportFixture(t)
	ctx, cancel := context.WithCancel(l.ctx)
	cancel()
	if err := runner.Run(ctx, job.Batch); err == nil {
		t.Fatal("cancelled lookup succeeded")
	}
	if _, err := l.st.SetBlock(l.ctx, core.BlockAsset, job.AssetID, "", core.BlockPhotos); err != nil {
		t.Fatal(err)
	}
	if err := runner.Run(l.ctx, job.Batch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(job.To); !os.IsNotExist(err) {
		t.Fatal("covered export was published")
	}
	history, err := l.st.VisibleExportJobs(l.ctx, 0)
	if err != nil || len(history) != 0 {
		t.Fatalf("covered path leaked to history: %+v %v", history, err)
	}
}

func TestExportRecoveryVerifiesPublishedBytesAndRemovesOwnTemporaryFile(t *testing.T) {
	l, job, runner := exportFixture(t)
	l.write(job.To, "published")
	tmp := filepath.Join(filepath.Dir(job.To), ".lumen-export-interrupted")
	l.write(tmp, "partial")
	digest := sha256.Sum256([]byte("published"))
	if err := l.st.SetExportJob(l.ctx, job.ID, core.ExportReady, "", tmp, hex.EncodeToString(digest[:])); err != nil {
		t.Fatal(err)
	}
	if err := runner.Recover(l.ctx, 0); err != nil {
		t.Fatal(err)
	}
	jobs, err := l.st.ExportJobs(l.ctx, job.Batch)
	if err != nil || jobs[0].State != core.ExportDone {
		t.Fatalf("recovery: %+v %v", jobs, err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("partial export remains")
	}
	if _, err := os.Stat(job.From); err != nil {
		t.Fatal("recovery altered original")
	}
}

func TestExportRecoveryWaitsForItsDestinationFolderWithoutHoldingUpOtherBatches(t *testing.T) {
	l, job, runner := exportFixture(t)
	destination := filepath.Dir(job.To)
	takenAway := destination + "-away"
	t.Cleanup(func() {
		if _, err := os.Stat(takenAway); err == nil {
			if err := os.Rename(takenAway, destination); err != nil {
				t.Error(err)
			}
		}
	})
	l.write(job.To, "complete output")
	d := sha256.Sum256([]byte("complete output"))
	tmp := filepath.Join(destination, ".lumen-export-owned")
	state := core.ExportReady
	if err := l.st.SetExportJob(l.ctx, job.ID, state, "", tmp, hex.EncodeToString(d[:])); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(destination, takenAway); err != nil {
		t.Fatal(err)
	}
	other := job
	other.To = filepath.Join(t.TempDir(), "other.jpg")
	batch, err := l.st.SaveExportPlan(l.ctx, []core.ExportJob{other})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Recover(l.ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err := runner.Run(l.ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err := runner.Recover(l.ctx, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery while destination is away: %v", err)
	}
	rows, err := l.st.ExportJobs(l.ctx, job.Batch)
	if err != nil || len(rows) != 1 || rows[0].State != state || rows[0].Temp != tmp {
		t.Fatalf("checkpoint lost while its folder was away: %+v, %v", rows, err)
	}
	if err := os.Rename(takenAway, destination); err != nil {
		t.Fatal(err)
	}
	if err := runner.Recover(l.ctx, job.Batch); err != nil {
		t.Fatal(err)
	}
	rows, err = l.st.ExportJobs(l.ctx, job.Batch)
	if err != nil || len(rows) != 1 || rows[0].State != core.ExportDone {
		t.Fatalf("returning destination was not settled: %+v, %v", rows, err)
	}
}

func TestExportRevalidatesAfterRenderingAndCleansTemporaryCopies(t *testing.T) {
	for _, reason := range []string{"cancel", "source", "privacy"} {
		t.Run(reason, func(t *testing.T) {
			l, original, runner := exportFixture(t)
			original.Options.Format = core.ExportPNG
			batch, err := l.st.SaveExportPlan(l.ctx, []core.ExportJob{original})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(l.ctx)
			defer cancel()
			runner.Render = func(_ context.Context, _ core.ExportJob, out io.Writer) error {
				switch reason {
				case "cancel":
					cancel()
				case "source":
					l.write(original.From, "changed source bytes")
				case "privacy":
					if _, err := l.st.SetBlock(l.ctx, core.BlockAsset, original.AssetID, "", core.BlockPhotos); err != nil {
						t.Fatal(err)
					}
				}
				_, err := io.WriteString(out, "rendered output")
				return err
			}
			if err := runner.Run(ctx, batch); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(original.To); !os.IsNotExist(err) {
				t.Fatal("invalidated export was published")
			}
			entries, err := os.ReadDir(filepath.Dir(original.To))
			if err != nil || len(entries) != 0 {
				t.Fatalf("temporary copies remain: %v %v", entries, err)
			}
			jobs, err := l.st.ExportJobs(l.ctx, batch)
			want := core.ExportFailed
			if reason == "cancel" {
				want = core.ExportCancelled
			}
			if err != nil || len(jobs) != 1 || jobs[0].State != want {
				t.Fatalf("outcome: %+v %v", jobs, err)
			}
		})
	}
}

func TestCopyNamesSkipNamesOnDiskAndNamesAlreadyPlanned(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	names := NewCopyNames(nil)
	names.Reserve(filepath.Join(dir, "A (2).JPG"))
	got, err := names.Take(t.Context(), dir, "a.jpg")
	if err != nil || got != filepath.Join(dir, "a (3).jpg") {
		t.Fatalf("first name = %q, %v", got, err)
	}
	if got, err := names.Take(t.Context(), dir, "a.jpg"); err != nil || got != filepath.Join(dir, "a (4).jpg") {
		t.Fatalf("the same name was reserved twice: %q, %v", got, err)
	}
	if got, err := names.Take(t.Context(), dir, "b.jpg"); err != nil || got != filepath.Join(dir, "b.jpg") {
		t.Fatalf("a free name was changed: %q, %v", got, err)
	}
}

func TestAnExportPreviewRefusesMissingFoldersFilesAndLinks(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	names := NewCopyNames(nil)
	if err := os.WriteFile(file, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := names.Take(t.Context(), filepath.Join(dir, "missing"), "copy.jpg"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing destination: %v", err)
	}
	if _, err := names.Take(t.Context(), file, "copy.jpg"); !errors.Is(err, ErrDestinationFolder) {
		t.Errorf("file destination: %v", err)
	}
	t.Run("links", func(t *testing.T) {
		link := filepath.Join(dir, "link")
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if _, err := names.Take(t.Context(), link, "copy.jpg"); !errors.Is(err, ErrDestinationFolder) {
			t.Errorf("linked destination: %v", err)
		}
	})
}

func TestRunningAnExportWhosePreviewWasReplacedReportsNotFound(t *testing.T) {
	l, job, runner := exportFixture(t)
	if _, err := l.st.SaveExportPlan(l.ctx, []core.ExportJob{job}); err != nil {
		t.Fatal(err)
	}
	if err := runner.Run(l.ctx, job.Batch); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("obsolete preview succeeded: %v", err)
	}
	if _, err := os.Stat(job.To); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("obsolete preview published an output")
	}
}

func TestExportNamePlanningHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewCopyNames(nil).Take(ctx, t.TempDir(), "copy.jpg"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled preview: %v", err)
	}
}

func TestLargeExportCancelsTheRemainingPagesAndRetriesWithoutReplacingOutputs(t *testing.T) {
	l, first, runner := exportFixture(t)
	jobs := make([]core.ExportJob, 260)
	for i := range jobs {
		jobs[i] = first
		jobs[i].Options.Format = core.ExportPNG
		jobs[i].To = filepath.Join(filepath.Dir(first.To), fmt.Sprintf("copy-%03d.jpg", i))
	}
	batch, err := l.st.SaveExportPlan(l.ctx, jobs)
	if err != nil {
		t.Fatal(err)
	}
	l.write(jobs[0].To, "keep this collision")
	ctx, cancel := context.WithCancel(l.ctx)
	defer cancel()
	runner.Render = func(_ context.Context, job core.ExportJob, out io.Writer) error {
		if job.To == jobs[129].To {
			cancel()
		}
		_, err := io.WriteString(out, "rendered output")
		return err
	}
	if err := runner.Run(ctx, batch); err != nil {
		t.Fatal(err)
	}
	checkOutcomes := func(retried bool) {
		t.Helper()
		outcomes, err := l.st.ExportJobs(l.ctx, batch)
		if err != nil || len(outcomes) != len(jobs) {
			t.Fatalf("outcomes: %d, %v", len(outcomes), err)
		}
		for i, job := range outcomes {
			want := core.ExportDone
			switch {
			case i == 0:
				want = core.ExportFailed
			case i >= 129 && !retried:
				want = core.ExportCancelled
			}
			if job.State != want || job.Temp != "" {
				t.Fatalf("row %d = %+v, want %s", i, job, want)
			}
		}
	}
	checkOutcomes(false)
	runner.Render = func(_ context.Context, job core.ExportJob, out io.Writer) error {
		if job.To > jobs[0].To && job.To < jobs[129].To {
			t.Fatalf("retry rendered a settled row: %s", job.To)
		}
		_, err := io.WriteString(out, "retried output")
		return err
	}
	if err := runner.Run(l.ctx, batch); err != nil {
		t.Fatal(err)
	}
	checkOutcomes(true)
	for i, want := range map[int]string{0: "keep this collision", 128: "rendered output", 129: "retried output", 259: "retried output"} {
		data, err := os.ReadFile(jobs[i].To)
		if err != nil || string(data) != want {
			t.Errorf("copy %d = %q, %v", i, data, err)
		}
	}
}
