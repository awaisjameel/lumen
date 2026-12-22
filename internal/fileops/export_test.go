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
	"sync/atomic"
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
	// One file at a time, nothing after the cancelling row begins.
	runner.Workers = 1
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

// convertedExports journals n PNG copies of the fixture's photo beside its
// planned copy.
func convertedExports(t *testing.T, l library, first core.ExportJob, n int) (int64, []core.ExportJob) {
	t.Helper()
	jobs := make([]core.ExportJob, n)
	for i := range jobs {
		jobs[i] = first
		jobs[i].Options = core.ExportOptions{Format: core.ExportPNG, Side: media.RenderSideMin, Frame: -1}
		jobs[i].To = filepath.Join(filepath.Dir(first.To), fmt.Sprintf("copy-%02d.png", i))
	}
	batch, err := l.st.SaveExportPlan(l.ctx, jobs)
	if err != nil {
		t.Fatal(err)
	}
	return batch, jobs
}

// renderTogether is a render no file finishes until n are rendering together.
func renderTogether(n int32) func(context.Context, core.ExportJob, io.Writer) error {
	var rendering atomic.Int32
	together := make(chan struct{})
	return func(ctx context.Context, _ core.ExportJob, out io.Writer) error {
		if rendering.Add(1) == n {
			close(together)
		}
		select {
		case <-together:
		case <-time.After(5 * time.Second):
			return errors.New("rendered alone")
		case <-ctx.Done():
			return ctx.Err()
		}
		_, err := io.WriteString(out, "rendered output")
		return err
	}
}

func TestAnExportPublishesSeveralFilesAtOnceWhereNoDriveSeeks(t *testing.T) {
	l, first, runner := exportFixture(t)
	if _, err := l.st.SetCPUThreads(l.ctx, 2); err != nil {
		t.Fatal(err)
	}
	batch, jobs := convertedExports(t, l, first, 3)
	var probed []string
	runner.drives.SeekPenalty = func(_ context.Context, drive string) (bool, error) {
		probed = append(probed, drive)
		return false, nil
	}
	runner.Render = renderTogether(2)
	if err := runner.Run(l.ctx, batch); err != nil {
		t.Fatal(err)
	}
	rows, err := l.st.ExportJobs(l.ctx, batch)
	if err != nil || len(rows) != len(jobs) {
		t.Fatalf("outcomes: %+v, %v", rows, err)
	}
	for _, row := range rows {
		if row.State != core.ExportDone {
			t.Fatalf("%s = %s (%s)", row.To, row.State, row.Error)
		}
	}
	if len(probed) == 0 || len(slices.Compact(slices.Sorted(slices.Values(probed)))) != len(probed) {
		t.Fatalf("each drive is asked once, asked %q", probed)
	}
}

// splitDrives puts the photos on one drive and the copies on another, each
// quick or not, and counts how often each is asked.
func splitDrives(runner *ExportRunner, photos string, quickPhotos, quickCopies bool) map[string]int {
	asked := map[string]int{}
	runner.drives = Drives{
		mount: func(folder string) (string, error) {
			if core.IsWithin(folder, photos) {
				return "photos", nil
			}
			return "copies", nil
		},
		SeekPenalty: func(_ context.Context, drive string) (bool, error) {
			asked[drive]++
			if drive == "photos" {
				return !quickPhotos, nil
			}
			return !quickCopies, nil
		},
	}
	return asked
}

func TestAnExportTakesThePaceOfItsDrives(t *testing.T) {
	l, first, runner := exportFixture(t)
	photos := filepath.Dir(first.From)
	several := func(side int, inTurn bool) int {
		return exportShare(core.DefaultCPUThreads(), 4, exportMemory(side, inTurn), core.PhysicalMemory())
	}
	check := func(t *testing.T, batch int64, quickPhotos, quickCopies bool, want int, inTurn bool) {
		t.Helper()
		asked := splitDrives(runner, photos, quickPhotos, quickCopies)
		got, err := runner.pace(l.ctx, batch)
		if err != nil || got.workers != want || (got.writing != nil) != inTurn || cap(got.writing) > 1 {
			t.Fatalf("pace = %d files, %d written in turn, %v; want %d, in turn %v", got.workers, cap(got.writing), err, want, inTurn)
		}
		for drive, times := range asked {
			if times != 1 {
				t.Errorf("the %s drive was asked %d times", drive, times)
			}
		}
	}

	originals := make([]core.ExportJob, 4)
	for i := range originals {
		originals[i] = first
		originals[i].To = filepath.Join(filepath.Dir(first.To), fmt.Sprintf("original-%d.jpg", i))
	}
	batch, err := l.st.SaveExportPlan(l.ctx, originals)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("originals", func(t *testing.T) {
		check(t, batch, true, true, several(0, false), false)
		check(t, batch, true, false, 1, false)
		check(t, batch, false, true, 1, false)
	})

	batch, _ = convertedExports(t, l, first, 4)
	t.Run("converted copies", func(t *testing.T) {
		check(t, batch, true, true, several(media.RenderSideMin, false), false)
		inTurn := several(media.RenderSideMin, true)
		check(t, batch, true, false, inTurn, inTurn > 1)
		check(t, batch, false, true, 1, false)
		check(t, batch, false, false, 1, false)
	})

	runner.drives = Drives{SeekPenalty: func(context.Context, string) (bool, error) { return false, errors.New("remote drive") }}
	if got, err := runner.pace(l.ctx, batch); err != nil || got.workers != 1 {
		t.Fatalf("a drive that cannot say = %d files, %v", got.workers, err)
	}
	ctx, cancel := context.WithCancel(l.ctx)
	cancel()
	runner.drives.SeekPenalty = func(context.Context, string) (bool, error) { return false, nil }
	if got, err := runner.pace(ctx, batch); !errors.Is(err, context.Canceled) || got.workers > 1 {
		t.Fatalf("cancelled choice = %d, %v", got.workers, err)
	}
	runner.Workers = 6
	runner.drives.SeekPenalty = func(context.Context, string) (bool, error) {
		t.Fatal("an explicit worker count asked the drives")
		return false, nil
	}
	if got, err := runner.pace(l.ctx, batch); err != nil || got.workers != 6 || got.writing != nil {
		t.Fatalf("explicit workers = %+v, %v", got, err)
	}
}

func TestAnExportShareFollowsTheCPUBudgetTheFilesLeftAndTheMemory(t *testing.T) {
	quick := min(8, core.MaxCPUThreads())
	each := exportMemory(4096, false)
	for _, tc := range []struct {
		name             string
		threads, pending int
		each, memory     uint64
		want             int
	}{
		{"originals need no memory", 2, 10, exportMemory(0, true), 0, min(2, quick)},
		{"no more than the files left", 32, 3, 0, 0, min(3, quick)},
		{"nothing left", 4, 0, 0, 0, 1},
		{"at most eight", 64, 100, 0, 0, quick},
		{"converted copies within a quarter of memory", 8, 100, each, 4 * 2 * each, min(2, quick)},
		{"copies awaiting their turn need more", 8, 100, exportMemory(4096, true), 4 * 2 * each, 1},
		{"memory unknown", 8, 100, each, 0, 1},
	} {
		if got := exportShare(tc.threads, tc.pending, tc.each, tc.memory); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestConvertedCopiesArePreparedAtOnceForADriveWrittenInTurn(t *testing.T) {
	l, first, runner := exportFixture(t)
	if _, err := l.st.SetCPUThreads(l.ctx, 2); err != nil {
		t.Fatal(err)
	}
	batch, jobs := convertedExports(t, l, first, 5)
	splitDrives(runner, filepath.Dir(first.From), true, false)
	runner.Render = renderTogether(2)
	if err := runner.Run(l.ctx, batch); err != nil {
		t.Fatal(err)
	}
	rows, err := l.st.ExportJobs(l.ctx, batch)
	if err != nil || len(rows) != len(jobs) {
		t.Fatalf("outcomes: %+v, %v", rows, err)
	}
	for _, row := range rows {
		digest, _, err := FileDigest(l.ctx, row.To)
		if row.State != core.ExportDone || row.Temp != "" || err != nil || digest != row.Digest {
			t.Errorf("%s = %s (%s), its bytes match the journal: %v, %v", row.To, row.State, row.Error, digest == row.Digest, err)
		}
	}
}

func TestACopyAwaitingItsTurnTouchesNeitherTheDriveNorItsRow(t *testing.T) {
	l, first, runner := exportFixture(t)
	batch, _ := convertedExports(t, l, first, 2)
	jobs, err := l.st.ExportJobs(l.ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	rendered := make(chan struct{}, len(jobs))
	runner.Render = func(_ context.Context, _ core.ExportJob, out io.Writer) error {
		_, err := io.WriteString(out, "rendered output")
		rendered <- struct{}{}
		return err
	}
	check := func(i int, want core.ExportState, copies int) {
		t.Helper()
		rows, err := l.st.ExportJobs(l.ctx, batch)
		if err != nil {
			t.Fatal(err)
		}
		if row := rows[i]; row.State != want || row.Temp != "" {
			t.Fatalf("row %d = %s with copy %q, want %s", i, row.State, row.Temp, want)
		}
		if entries, err := os.ReadDir(filepath.Dir(first.To)); err != nil || len(entries) != copies {
			t.Fatalf("the destination holds %d files, want %d: %v", len(entries), copies, err)
		}
	}
	writing := make(writeTurn, 1)
	if err := writing.take(l.ctx); err != nil { // another file is being written
		t.Fatal(err)
	}
	settled := make(chan error, 1)
	waits := func() {
		t.Helper()
		<-rendered
		select {
		case err := <-settled:
			t.Fatalf("a copy settled while another file was being written: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
	}

	// Cancelled while it waits, it leaves nothing behind.
	ctx, cancel := context.WithCancel(l.ctx)
	defer cancel()
	go func() { settled <- runner.settle(ctx, jobs[0], writing) }()
	waits()
	check(0, core.ExportPlanned, 0)
	cancel()
	if err := <-settled; err != nil {
		t.Fatal(err)
	}
	check(0, core.ExportCancelled, 0)

	// Given its turn, it publishes and passes the turn on.
	go func() { settled <- runner.settle(l.ctx, jobs[1], writing) }()
	waits()
	check(1, core.ExportPlanned, 0)
	writing.release()
	if err := <-settled; err != nil {
		t.Fatal(err)
	}
	check(1, core.ExportDone, 1)
	if len(writing) != 0 {
		t.Fatal("a published copy kept the turn")
	}
}

func TestAConvertedCopyIsNotRenderedForAFolderThatIsAway(t *testing.T) {
	l, first, runner := exportFixture(t)
	batch, _ := convertedExports(t, l, first, 1)
	jobs, err := l.st.ExportJobs(l.ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(first.To)); err != nil {
		t.Fatal(err)
	}
	runner.Render = func(context.Context, core.ExportJob, io.Writer) error {
		t.Error("rendered with nowhere to write")
		return nil
	}
	if err := runner.settle(l.ctx, jobs[0], make(writeTurn, 1)); err != nil {
		t.Fatal(err)
	}
	if rows, err := l.st.ExportJobs(l.ctx, batch); err != nil || rows[0].State != core.ExportFailed || rows[0].Error != ReasonMissing {
		t.Fatalf("outcome: %+v, %v", rows, err)
	}
}

func TestCancellingAnExportOfSeveralFilesAtOnceKeepsTheOutcomesItRecorded(t *testing.T) {
	l, first, runner := exportFixture(t)
	batch, jobs := convertedExports(t, l, first, 20)
	l.write(jobs[0].To, "keep this collision")
	ctx, cancel := context.WithCancel(l.ctx)
	defer cancel()
	// Row 1 holds one worker until the run is cancelled, so the other takes
	// every further row in turn until row 8 cancels the run.
	runner.Workers = 2
	unreadable := errors.New("unreadable source")
	runner.Render = func(ctx context.Context, job core.ExportJob, out io.Writer) error {
		switch job.To {
		case jobs[1].To:
			<-ctx.Done()
			return ctx.Err()
		case jobs[4].To:
			return unreadable
		case jobs[8].To:
			cancel()
		}
		_, err := io.WriteString(out, "rendered output")
		return err
	}
	if err := runner.Run(ctx, batch); err != nil {
		t.Fatal(err)
	}
	rows, err := l.st.ExportJobs(l.ctx, batch)
	if err != nil || len(rows) != len(jobs) {
		t.Fatalf("outcomes: %d, %v", len(rows), err)
	}
	for i, row := range rows {
		want, reason := core.ExportDone, ""
		switch {
		case i == 0:
			want, reason = core.ExportFailed, ReasonTaken
		case i == 4:
			want, reason = core.ExportFailed, exportReason(unreadable)
		case i == 1 || i >= 8:
			want = core.ExportCancelled
		}
		if row.State != want || row.Error != reason || row.Temp != "" {
			t.Errorf("row %d = %s (%q), want %s (%q)", i, row.State, row.Error, want, reason)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(first.To))
	if err != nil || len(entries) != 6 {
		t.Fatalf("destination holds %d entries, want the collision and five copies: %v", len(entries), err)
	}
	runner.Render = func(_ context.Context, _ core.ExportJob, out io.Writer) error {
		_, err := io.WriteString(out, "retried output")
		return err
	}
	if err := runner.Run(l.ctx, batch); err != nil {
		t.Fatal(err)
	}
	for i, want := range map[int]string{0: "keep this collision", 2: "rendered output", 1: "retried output", 4: "retried output", 19: "retried output"} {
		if data, err := os.ReadFile(jobs[i].To); err != nil || string(data) != want {
			t.Errorf("copy %d = %q, %v", i, data, err)
		}
	}
}
