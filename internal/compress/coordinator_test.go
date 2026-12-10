package compress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lumen/internal/core"
	"lumen/internal/fileops"
	"lumen/internal/scanner"
	"lumen/internal/store"
)

func compressionFixture(t *testing.T, mode core.CompressionMode) (coordinator *Coordinator, runID int64, sourcePath string) {
	t.Helper()
	path, codec := codecFixture(t, ".png", true)
	if mode == core.CompressReversible {
		path, codec = codecFixture(t, ".jpg", false)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	source, err := st.AddSource(t.Context(), filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := scanner.Fingerprint(t.Context(), path, info.Size())
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Ingest(t.Context(), []store.IngestItem{{SourceID: source.ID, Path: path, Size: info.Size(), MTime: info.ModTime().UnixNano(), Hash: hash, Kind: core.KindPhoto, Ext: filepath.Ext(path), TakenAt: time.Now().Unix(), DateFrom: core.DateFromFile}})
	if err != nil {
		t.Fatal(err)
	}
	c := &Coordinator{Store: st, Root: filepath.Join(t.TempDir(), "candidates"), Codec: codec}
	o := core.DefaultCompressionOptions()
	o.Mode = mode
	run, err := c.Plan(t.Context(), []core.CompressionInput{{AssetID: 1}}, "", o)
	if err != nil {
		t.Fatal(err)
	}
	return c, run, path
}

func firstJob(t *testing.T, c *Coordinator, run int64) core.CompressionJob {
	t.Helper()
	jobs, err := c.Store.CompressionJobs(t.Context(), run)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs: %+v %v", jobs, err)
	}
	return jobs[0]
}

func TestCompressionReviewsBeforePublishingAndRetainsAnnotationsAndExternalSidecars(t *testing.T) {
	c, run, source := compressionFixture(t, core.CompressCompatible)
	if err := c.Store.SetFavourite(t.Context(), 1, true); err != nil {
		t.Fatal(err)
	}
	sidecar := []byte("external XMP must stay external")
	if err := os.WriteFile(source+".xmp", sidecar, 0o600); err != nil {
		t.Fatal(err)
	}
	original, _, err := fileops.FileDigest(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Analyse(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	j := firstJob(t, c, run)
	if j.State != core.CompressionReady || j.OutputSize >= j.Size {
		t.Fatalf("candidate: %+v", j)
	}
	if _, err := os.Stat(j.To); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("analysis published a file")
	}
	if err := c.Commit(t.Context(), run, []int64{j.ID}); err != nil {
		t.Fatal(err)
	}
	j = firstJob(t, c, run)
	if j.State != core.CompressionDone || j.OutputAssetID == 0 || j.OutputAssetID == 1 {
		t.Fatalf("related output: %+v", j)
	}
	detail, err := c.Store.AssetDetail(t.Context(), j.OutputAssetID, false)
	if err != nil || !detail.Favourite {
		t.Fatalf("annotation lost: %+v %v", detail, err)
	}
	for _, path := range []string{source + ".xmp", j.To + ".xmp"} {
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, sidecar) {
			t.Fatalf("sidecar changed: %s", path)
		}
	}
	after, _, err := fileops.FileDigest(t.Context(), source)
	if err != nil || after != original {
		t.Fatal("source changed")
	}
	// A changed timestamp makes the scanner read the published bytes again.
	changed := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(j.To, changed, changed); err != nil {
		t.Fatal(err)
	}
	sources, err := c.Store.ListSources(t.Context())
	if err != nil || len(sources) != 1 {
		t.Fatalf("fixture sources: %+v, %v", sources, err)
	}
	scan := scanner.Scanner{Store: c.Store}
	rescan, err := scan.Scan(t.Context(), sources[0], "", scanner.Options{})
	if err != nil || rescan.Changed != 1 || rescan.NewAssets != 0 {
		t.Fatalf("rescan created a new identity for the published copy: %+v, %v", rescan, err)
	}
	file, err := c.Store.AssetFile(t.Context(), j.OutputAssetID, false)
	if err != nil || !slices.Contains(file.Paths, j.To) {
		t.Fatalf("the rescan lost the published path: %+v, %v", file, err)
	}
}

func TestCompressionRefusesChangedSourcesAndDestinationRaces(t *testing.T) {
	for _, changeSource := range []bool{true, false} {
		t.Run(map[bool]string{true: "source changes", false: "destination is taken"}[changeSource], func(t *testing.T) {
			c, run, source := compressionFixture(t, core.CompressCompatible)
			if err := c.Analyse(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			j := firstJob(t, c, run)
			path := j.To
			if changeSource {
				path = source
			}
			if err := os.WriteFile(path, []byte("keep this later work"), 0o600); err != nil {
				t.Fatal(err)
			}
			_ = c.Commit(t.Context(), run, []int64{j.ID})
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "keep this later work" {
				t.Fatal("later work overwritten")
			}
			if firstJob(t, c, run).State == core.CompressionDone {
				t.Fatal("changed source or destination accepted")
			}
		})
	}
}

func TestCompressionCancellationAndBlockingNeverPublishCandidates(t *testing.T) {
	c, run, _ := compressionFixture(t, core.CompressCompatible)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Analyse(ctx, run); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if err := c.Analyse(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	j := firstJob(t, c, run)
	_, err := c.Store.SetBlock(t.Context(), core.BlockAsset, 1, "", core.BlockPhotos)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Commit(t.Context(), run, []int64{j.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(j.To); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("blocked asset published")
	}
	if _, err := c.Store.VisibleCompressionJob(t.Context(), run, j.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("blocked history disclosed: %v", err)
	}
}

func TestReadyCandidatesSurviveRestartButInterruptedEncodingRequiresAnotherReview(t *testing.T) {
	c, run, _ := compressionFixture(t, core.CompressCompatible)
	if err := c.Analyse(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	j := firstJob(t, c, run)
	if err := c.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if firstJob(t, c, run).State != core.CompressionReady {
		t.Fatal("ready candidate lost on restart")
	}
	j.State = core.CompressionVerifying
	if err := c.Store.SetCompressionJob(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	if err := c.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if firstJob(t, c, run).State != core.CompressionPlanned {
		t.Fatal("interrupted verification trusted")
	}
	if _, err := os.Stat(j.Temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("interrupted candidate retained")
	}
}

func TestReversibleJPEGRestorationIsByteExactInsideAndOutsideTheLibrary(t *testing.T) {
	for _, outside := range []bool{false, true} {
		t.Run(map[bool]string{false: "inside", true: "outside"}[outside], func(t *testing.T) {
			c, initial, source := compressionFixture(t, core.CompressReversible)
			original, size, err := fileops.FileDigest(t.Context(), source)
			if err != nil {
				t.Fatal(err)
			}
			run := initial
			if outside {
				o := core.DefaultCompressionOptions()
				o.Mode = core.CompressReversible
				run, err = c.Plan(t.Context(), []core.CompressionInput{{AssetID: 1}}, t.TempDir(), o)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := c.Analyse(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			j := firstJob(t, c, run)
			if j.State != core.CompressionReady {
				t.Fatalf("reconstruction candidate: %+v", j)
			}
			if err := c.Commit(t.Context(), run, []int64{j.ID}); err != nil {
				t.Fatal(err)
			}
			restore, err := c.RestorePlan(t.Context(), run, j.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Analyse(t.Context(), restore); err != nil {
				t.Fatal(err)
			}
			r := firstJob(t, c, restore)
			if r.State != core.CompressionReady {
				t.Fatalf("restoration candidate: %+v", r)
			}
			if err := c.Commit(t.Context(), restore, []int64{r.ID}); err != nil {
				t.Fatal(err)
			}
			actual, n, err := fileops.FileDigest(t.Context(), r.To)
			if err != nil || actual != original || n != size {
				t.Fatalf("JPEG round trip: %s %d %v", actual, n, err)
			}
		})
	}
}

func TestRestartSettlesPublishedBytesOnceAndPreservesAnUnrelatedDestination(t *testing.T) {
	for _, valid := range []bool{true, false} {
		t.Run(map[bool]string{true: "published", false: "unrelated"}[valid], func(t *testing.T) {
			c, run, _ := compressionFixture(t, core.CompressCompatible)
			if err := c.Analyse(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			j := firstJob(t, c, run)
			data, err := os.ReadFile(j.Temp)
			if err != nil {
				t.Fatal(err)
			}
			if !valid {
				data[len(data)/2] ^= 1
			}
			if err := os.WriteFile(j.To, data, 0o600); err != nil {
				t.Fatal(err)
			}
			j.State = core.CompressionCommitting
			if err := c.Store.SetCompressionJob(t.Context(), j); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := c.Recover(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			got := firstJob(t, c, run)
			if valid && (got.State != core.CompressionDone || got.OutputAssetID == 0) || !valid && got.State != core.CompressionFailed {
				t.Fatalf("recovered: %+v", got)
			}
			actual, err := os.ReadFile(j.To)
			if err != nil || !bytes.Equal(actual, data) {
				t.Fatal("recovery modified the destination")
			}
		})
	}
}

// Waiting for the indexer's politeness can take hours. A block applied
// meanwhile stops that one file, with its reason, and never the whole run.
func TestABlockAppliedWhileAFileWaitsItsTurnStopsOnlyThatFile(t *testing.T) {
	c, run, _ := compressionFixture(t, core.CompressCompatible)
	c.Acquire = func(ctx context.Context, _ int) (context.Context, func(), int, error) {
		if _, err := c.Store.SetBlock(t.Context(), core.BlockAsset, 1, "", core.BlockPhotos); err != nil {
			t.Error(err)
		}
		<-ctx.Done()
		return ctx, nil, 0, ctx.Err()
	}
	if err := c.Analyse(t.Context(), run); err != nil {
		t.Fatalf("the run stopped with its blocked file: %v", err)
	}
	if j := firstJob(t, c, run); j.State != core.CompressionFailed || j.Reason != "not_visible" || j.Temp != "" {
		t.Fatalf("blocked file: %+v", j)
	}
}

func TestRecoverySettlesEveryRowEvenWhenOneCannotBeSettled(t *testing.T) {
	c, stuck, _ := compressionFixture(t, core.CompressCompatible)
	later, err := c.Plan(t.Context(), []core.CompressionInput{{AssetID: 1}}, "", core.DefaultCompressionOptions())
	if err != nil {
		t.Fatal(err)
	}
	// A candidate path outside the owned folder is never removed: that row stays in doubt.
	foreign := firstJob(t, c, stuck)
	foreign.State, foreign.Temp = core.CompressionEncoding, filepath.Join(t.TempDir(), "elsewhere", "candidate")
	if err := c.Store.SetCompressionJob(t.Context(), foreign); err != nil {
		t.Fatal(err)
	}
	interrupted := firstJob(t, c, later)
	interrupted.State = core.CompressionVerifying
	if err := c.Store.SetCompressionJob(t.Context(), interrupted); err != nil {
		t.Fatal(err)
	}
	if err := c.Recover(t.Context()); !errors.Is(err, ErrPlan) {
		t.Fatalf("recovery: %v, want the row it could not settle", err)
	}
	if j := firstJob(t, c, stuck); j.State != core.CompressionEncoding {
		t.Fatalf("the row in doubt was settled: %+v", j)
	}
	if j := firstJob(t, c, later); j.State != core.CompressionPlanned || j.Reason != "interrupted" {
		t.Fatalf("a later row was left unsettled: %+v", j)
	}
}

// A review never saved or cancelled keeps its candidate file. Once history no
// longer reaches its run, nothing in the interface could discard it.
func TestRunsOlderThanHistoryReachesAreRemovedWithTheirCandidates(t *testing.T) {
	c, old, _ := compressionFixture(t, core.CompressCompatible)
	if err := c.Analyse(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	candidate := firstJob(t, c, old)
	if candidate.State != core.CompressionReady {
		t.Fatalf("candidate: %+v", candidate)
	}
	for range core.CompressionHistoryRuns - 1 {
		if _, err := c.Store.SaveCompressionPlan(t.Context(), core.DefaultCompressionOptions(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(candidate.Temp); err != nil {
		t.Fatalf("a candidate history still reaches was removed: %v", err)
	}
	if _, err := c.Store.SaveCompressionPlan(t.Context(), core.DefaultCompressionOptions(), nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(candidate.Temp)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an unreachable candidate was kept: %v", err)
	}
	if _, err := c.Store.CompressionRun(t.Context(), old); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an unreachable run was kept: %v", err)
	}
}

func TestAnalysisSharesARunsThreadsBetweenFilesAndTheirEncoders(t *testing.T) {
	const gib = 1 << 30
	for _, tc := range []struct {
		threads, pending int
		memory           uint64
		workers, perFile int
	}{
		{1, 100, 32 * gib, 1, 1},
		{8, 100, 32 * gib, 8, 1},
		{8, 3, 32 * gib, 3, 2},
		{8, 1, 32 * gib, 1, 8},
		{8, 0, 32 * gib, 1, 8},
		{8, 100, 8 * gib, 2, 4},
		{8, 100, 2 * gib, 1, 8},
		{8, 100, 0, 1, 8},
	} {
		workers, perFile := analysisShare(tc.threads, tc.pending, tc.memory)
		if workers != tc.workers || perFile != tc.perFile {
			t.Errorf("%d threads, %d files, %d GiB: %d files of %d threads, want %d of %d",
				tc.threads, tc.pending, tc.memory/gib, workers, perFile, tc.workers, tc.perFile)
		}
	}
}

// batchFixture plans files PNG sources holding data in one folder. They are
// never encoded: the tests stop each file at its turn for the CPU budget, or
// stand in for analysis with readyCandidates.
func batchFixture(tb testing.TB, files, threads int, data []byte) (c *Coordinator, runID int64) {
	tb.Helper()
	dir := tb.TempDir()
	st, err := store.Open(filepath.Join(tb.TempDir(), "library.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := st.Close(); err != nil {
			tb.Error(err)
		}
	})
	source, err := st.AddSource(tb.Context(), dir)
	if err != nil {
		tb.Fatal(err)
	}
	items := make([]store.IngestItem, files)
	inputs := make([]core.CompressionInput, files)
	for i := range files {
		path := filepath.Join(dir, fmt.Sprintf("%d.png", i))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			tb.Fatal(err)
		}
		items[i] = store.IngestItem{SourceID: source.ID, Path: path, Hash: []byte(path), Size: int64(len(data)), Kind: core.KindPhoto, Ext: ".png", TakenAt: time.Now().Unix(), DateFrom: core.DateFromFile}
		inputs[i].AssetID = int64(i + 1)
	}
	if _, err := st.Ingest(tb.Context(), items); err != nil {
		tb.Fatal(err)
	}
	c = &Coordinator{Store: st, Root: filepath.Join(tb.TempDir(), "candidates")}
	options := core.DefaultCompressionOptions()
	options.Threads = threads
	if runID, err = c.Plan(tb.Context(), inputs, "", options); err != nil {
		tb.Fatal(err)
	}
	return c, runID
}

// readyCandidates stands in for analysis: each planned row gets a candidate
// holding candidate, checkpointed ready as analysis leaves a reviewed row.
func readyCandidates(tb testing.TB, c *Coordinator, run int64, candidate []byte) (ids []int64) {
	tb.Helper()
	ctx := tb.Context()
	jobs, err := c.Store.CompressionJobs(ctx, run)
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.MkdirAll(c.Root, 0o750); err != nil {
		tb.Fatal(err)
	}
	for _, j := range jobs {
		dir := filepath.Join(c.Root, fmt.Sprintf("run-%d-job-%d-ready", run, j.ID))
		if err := os.Mkdir(dir, 0o750); err != nil {
			tb.Fatal(err)
		}
		j.Temp = filepath.Join(dir, "candidate")
		if err := os.WriteFile(j.Temp, candidate, 0o600); err != nil {
			tb.Fatal(err)
		}
		if j.Digest, _, err = fileops.FileDigest(ctx, j.From); err != nil {
			tb.Fatal(err)
		}
		if j.OutputDigest, j.OutputSize, err = fileops.FileDigest(ctx, j.Temp); err != nil {
			tb.Fatal(err)
		}
		j.State = core.CompressionReady
		if err := c.Store.SetCompressionJob(ctx, j); err != nil {
			tb.Fatal(err)
		}
		ids = append(ids, j.ID)
	}
	return ids
}

// errTurn stops a file at its turn, after the test has seen it ask.
var errTurn = errors.New("the test ended this file's turn")

// The JPEG tools and the PNG verifier use one thread each, so a run given
// several analyses several files at once instead of one file with them all.
func TestAnalysisWorksOnSeveralFilesAtOnceWithinTheRunsThreads(t *testing.T) {
	if workers, _ := analysisShare(2, 3, core.PhysicalMemory()); workers < 2 {
		t.Skip("this PC's memory allows one file at a time")
	}
	for _, tc := range []struct{ files, threads, together, perFile int }{
		{3, 2, 2, 1},
		{1, 2, 1, 2},
		{3, 1, 1, 1},
	} {
		t.Run(fmt.Sprintf("%d files, %d threads", tc.files, tc.threads), func(t *testing.T) {
			c, run := batchFixture(t, tc.files, tc.threads, []byte("source"))
			var mu sync.Mutex
			waiting, most := 0, 0
			var granted []int
			all := make(chan struct{})
			var arrived sync.Once
			c.Acquire = func(ctx context.Context, threads int) (context.Context, func(), int, error) {
				mu.Lock()
				waiting++
				most = max(most, waiting)
				granted = append(granted, threads)
				if waiting == tc.together {
					arrived.Do(func() { close(all) })
				}
				mu.Unlock()
				select { // the turn ends once the expected files are all waiting, or never come
				case <-all:
				case <-time.After(300 * time.Millisecond):
				}
				mu.Lock()
				waiting--
				mu.Unlock()
				return ctx, nil, 0, errTurn
			}
			if err := c.Analyse(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			if most != tc.together {
				t.Errorf("%d files waited together, want %d", most, tc.together)
			}
			if len(granted) != tc.files {
				t.Fatalf("%d files asked for threads, want %d", len(granted), tc.files)
			}
			for _, n := range granted {
				if n != tc.perFile {
					t.Errorf("a file asked for %d threads, want %d", n, tc.perFile)
				}
			}
			jobs, err := c.Store.CompressionJobs(t.Context(), run)
			if err != nil {
				t.Fatal(err)
			}
			for _, j := range jobs {
				if j.State != core.CompressionFailed || j.Temp != "" {
					t.Errorf("a file whose turn failed was left %s with %q", j.State, j.Temp)
				}
			}
		})
	}
}

// quickDrives answers every drive probe with a drive that does not seek,
// recording the drives asked.
func quickDrives(c *Coordinator) (probed *[]string) {
	probed = new([]string)
	c.seekPenalty = func(_ context.Context, drive string) (bool, error) {
		*probed = append(*probed, drive)
		return false, nil
	}
	return probed
}

func TestACommitPublishesSeveralRowsAtOnceWhereNoDriveSeeks(t *testing.T) {
	c, run := batchFixture(t, 3, 1, []byte("the original source"))
	if _, err := c.Store.SetCPUThreads(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	ids := readyCandidates(t, c, run, []byte("smaller"))
	probed := quickDrives(c)
	// No row publishes until two are publishing together.
	publisher := &fileops.CompressionPublisher{Store: c.Store}
	var publishing atomic.Int32
	together := make(chan struct{})
	c.commit = func(ctx context.Context, j core.CompressionJob) error {
		if publishing.Add(1) == 2 {
			close(together)
		}
		select {
		case <-together:
		case <-time.After(5 * time.Second):
			return errors.New("published alone")
		case <-ctx.Done():
			return ctx.Err()
		}
		return publisher.Commit(ctx, j)
	}
	if err := c.Commit(t.Context(), run, ids); err != nil {
		t.Fatal(err)
	}
	jobs, err := c.Store.CompressionJobs(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.State != core.CompressionDone || j.Temp != "" {
			t.Fatalf("%s = %s (%s), candidate %q", j.To, j.State, j.Reason, j.Temp)
		}
		if data, err := os.ReadFile(j.To); err != nil || string(data) != "smaller" {
			t.Fatalf("%s holds %q, %v", j.To, data, err)
		}
		if data, err := os.ReadFile(j.From); err != nil || string(data) != "the original source" {
			t.Fatalf("source %s changed to %q, %v", j.From, data, err)
		}
	}
	if len(*probed) == 0 || len(slices.Compact(slices.Sorted(slices.Values(*probed)))) != len(*probed) {
		t.Fatalf("each drive is asked once, asked %q", *probed)
	}
	if run, err := c.Store.CompressionRun(t.Context(), run); err != nil || run.State != core.CompressionDone {
		t.Fatalf("run %+v, %v", run, err)
	}
}

func TestACommitKeepsToOneRowAtATimeWhereADriveSeeksOrCannotSay(t *testing.T) {
	c, run := batchFixture(t, 4, 1, []byte("source"))
	readyCandidates(t, c, run, []byte("small"))
	jobs, err := c.Store.CompressionJobs(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		seeks bool
		err   error
		want  int
	}{
		{name: "spinning", seeks: true, want: 1},
		{name: "cannot say", err: errors.New("remote drive"), want: 1},
		{name: "solid state", want: min(core.DriveWorkers(core.DefaultCPUThreads()), len(jobs))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.seekPenalty = func(context.Context, string) (bool, error) { return tc.seeks, tc.err }
			if got, err := c.publishers(t.Context(), jobs); err != nil || got != tc.want {
				t.Fatalf("publishers = %d, %v; want %d", got, err, tc.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.seekPenalty = func(context.Context, string) (bool, error) { return false, nil }
	if got, err := c.publishers(ctx, jobs); !errors.Is(err, context.Canceled) || got > 1 {
		t.Fatalf("cancelled choice = %d, %v", got, err)
	}
}

// Rows publishing at once cannot each take the file-operation owner, which
// refuses a second holder, so a commit takes it once for all its rows.
func TestACommitTakesTheFileOperationOwnerOnceForAllItsRows(t *testing.T) {
	c, run := batchFixture(t, 3, 1, []byte("source"))
	if _, err := c.Store.SetCPUThreads(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	ids := readyCandidates(t, c, run, []byte("small"))
	quickDrives(c)
	errBusy := errors.New("another file operation is running")
	var held, admitted atomic.Int32
	c.Admit = func(ctx context.Context) (context.Context, func(), error) {
		admitted.Add(1)
		if !held.CompareAndSwap(0, 1) {
			return ctx, nil, errBusy
		}
		return ctx, func() { held.Store(0) }, nil
	}
	held.Store(1) // another operation holds the owner
	if err := c.Commit(t.Context(), run, ids); !errors.Is(err, errBusy) {
		t.Fatalf("commit while the owner is held: %v", err)
	}
	for _, j := range runRows(t, c, run) {
		if j.State != core.CompressionReady {
			t.Fatalf("a refused commit left %s %s (%s)", j.To, j.State, j.Reason)
		}
	}
	held.Store(0)
	admitted.Store(0)
	if err := c.Commit(t.Context(), run, ids); err != nil {
		t.Fatal(err)
	}
	if n := admitted.Load(); n != 1 {
		t.Fatalf("the owner was taken %d times for one commit", n)
	}
	for _, j := range runRows(t, c, run) {
		if j.State != core.CompressionDone {
			t.Fatalf("%s = %s (%s)", j.To, j.State, j.Reason)
		}
	}
}

func TestCancellingACommitLeavesTheRowsItHadNotPublishedReady(t *testing.T) {
	c, run := batchFixture(t, 3, 1, []byte("source"))
	if _, err := c.Store.SetCPUThreads(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	ids := readyCandidates(t, c, run, []byte("small"))
	quickDrives(c)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	publisher := &fileops.CompressionPublisher{Store: c.Store}
	c.commit = func(_ context.Context, j core.CompressionJob) error {
		cancel() // the user cancels as the first rows begin
		return publisher.Commit(ctx, j)
	}
	if err := c.Commit(ctx, run, ids); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled commit: %v", err)
	}
	for _, j := range runRows(t, c, run) {
		if j.State != core.CompressionReady || j.Reason != "" {
			t.Fatalf("a cancelled commit left %s %s (%s)", j.To, j.State, j.Reason)
		}
		if _, err := os.Lstat(j.To); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a cancelled commit published %s: %v", j.To, err)
		}
	}
	c.commit = nil
	if err := c.Commit(t.Context(), run, ids); err != nil {
		t.Fatal(err)
	}
	for _, j := range runRows(t, c, run) {
		if j.State != core.CompressionDone {
			t.Fatalf("retry left %s %s (%s)", j.To, j.State, j.Reason)
		}
	}
}

// runRows is every row of the run, as its journal says.
func runRows(t *testing.T, c *Coordinator, run int64) []core.CompressionJob {
	t.Helper()
	jobs, err := c.Store.CompressionJobs(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

// BenchmarkCommit publishes 24 reviewed candidates of 12 MiB beside sources
// of 16 MiB: each row reads its source and candidate whole, then writes,
// flushes and reads back its output. TMP and TEMP choose the drive.
func BenchmarkCommit(b *testing.B) {
	const files = 24
	source := bytes.Repeat([]byte("original"), 2<<20)
	candidate := source[:12<<20]
	for b.Loop() {
		b.StopTimer()
		c, run := batchFixture(b, files, 1, source)
		ids := readyCandidates(b, c, run, candidate)
		b.StartTimer()
		if err := c.Commit(b.Context(), run, ids); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		jobs, err := c.Store.CompressionJobs(b.Context(), run)
		if err != nil {
			b.Fatal(err)
		}
		for _, j := range jobs {
			if j.State != core.CompressionDone {
				b.Fatalf("%s = %s (%s)", j.To, j.State, j.Reason)
			}
		}
		b.StartTimer()
	}
	b.SetBytes(files * int64(len(source)+len(candidate)))
}
