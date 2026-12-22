//go:build windows

package services

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/compress"
	"lumen/internal/core"
	"lumen/internal/fileops"
	"lumen/internal/store"
)

// These name an existing folder on the drive that holds a batch's photos and
// the one its exports go to. The library stays with TMP and TEMP, as a real
// library stays on the PC while photos and copies are on other drives.
const (
	batchPhotosEnv  = "LUMEN_BATCH_BENCH_PHOTOS"
	batchExportsEnv = "LUMEN_BATCH_BENCH_EXPORTS"
)

// batchFolder makes a scratch folder in the one env names, and removes only
// that. Without env it is an ordinary temporary folder.
func batchFolder(b *testing.B, env string) string {
	b.Helper()
	root := os.Getenv(env)
	if root == "" {
		return b.TempDir()
	}
	dir, err := os.MkdirTemp(root, "lumen-batch-bench-") //nolint:usetesting // b.TempDir cannot choose the drive
	benchCheck(b, err)
	b.Cleanup(func() { benchCheck(b, os.RemoveAll(dir)) })
	return dir
}

// BenchmarkFileBatches measures the real planners, journals and filesystem
// runners on scratch files. TMP and TEMP choose the drive for the fixture,
// and batchPhotosEnv and batchExportsEnv other drives for its files.
func BenchmarkFileBatches(b *testing.B) {
	// Small copies wait mostly on each new file's flush; photo-sized ones
	// also on reading and hashing their bytes.
	for _, c := range []struct {
		name        string
		files, size int
	}{{"export", 384, 64 << 10}, {"export-photos", 24, 16 << 20}} {
		b.Run(c.name, func(b *testing.B) {
			data := bytes.Repeat([]byte("original media"), c.size/14)
			var planning, running time.Duration
			for b.Loop() {
				b.StopTimer()
				st, _, ids := fileBatchFixture(b, c.files, ".jpg", data, true)
				service := NewLibraryService(st, nil, nil, nil)
				b.Cleanup(func() { benchCheck(b, service.ServiceShutdown()) })
				destination := batchFolder(b, batchExportsEnv)
				b.StartTimer()
				start := time.Now()
				plan, err := service.PlanExport(b.Context(), ids, destination, core.ExportOptions{Format: core.ExportOriginal})
				planning += time.Since(start)
				benchCheck(b, err)
				start = time.Now()
				done, err := service.RunExport(b.Context(), plan[0].Batch)
				running += time.Since(start)
				benchCheck(b, err)
				if len(done) != c.files {
					b.Fatalf("export outcomes: %d", len(done))
				}
				for _, row := range done {
					if row.State != core.ExportDone {
						b.Fatalf("export failed: %s", row.Error)
					}
				}
			}
			reportBatchPhase(b, "plan", planning)
			reportBatchPhase(b, "copy-and-publish", running)
			b.SetBytes(int64(c.files * len(data)))
		})
	}
	b.Run("export-converted", benchmarkConvertedExport)
	b.Run("organise", func(b *testing.B) {
		const files = 320
		var planning, moving, undoing time.Duration
		for b.Loop() {
			b.StopTimer()
			st, _, _ := fileBatchFixture(b, files, ".jpg", []byte("original media"), false)
			service := NewLibraryService(st, nil, nil, nil)
			runner := fileops.Runner{Store: st}
			b.StartTimer()
			start := time.Now()
			plan, err := service.PlanOrganise(b.Context(), "{Year}/{Name}", 0)
			planning += time.Since(start)
			benchCheck(b, err)
			start = time.Now()
			benchCheck(b, runner.Run(b.Context(), plan.RunID))
			moving += time.Since(start)
			start = time.Now()
			benchCheck(b, runner.Undo(b.Context(), plan.RunID))
			undoing += time.Since(start)
			counts, err := st.OrganiseCounts(b.Context(), plan.RunID)
			benchCheck(b, err)
			if counts[core.MoveUndone] != files {
				b.Fatalf("Undo outcomes: %+v", counts)
			}
		}
		reportBatchPhase(b, "plan", planning)
		reportBatchPhase(b, "move", moving)
		reportBatchPhase(b, "undo", undoing)
	})
	// Each format runs one file at a time and with the default indexing
	// budget, which analysis shares between files and their encoders.
	for _, format := range []string{".png", ".jpg"} {
		for _, threads := range []int{1, core.DefaultCPUThreads()} {
			b.Run(fmt.Sprintf("compression%s/threads-%d", format, threads), func(b *testing.B) {
				benchmarkCompressionBatch(b, format, threads)
			})
		}
	}
	b.Run("png-codec", func(b *testing.B) {
		codec, raw := compressionBatchFixture(b, ".png")
		dir := b.TempDir()
		source := filepath.Join(dir, "source.png")
		benchCheck(b, os.WriteFile(source, raw, 0o600))
		options := core.DefaultCompressionOptions()
		options.Effort = core.CompressFast
		var encoding, verifying time.Duration
		for b.Loop() {
			b.StopTimer()
			work := b.TempDir()
			b.StartTimer()
			start := time.Now()
			var verifyStart time.Time
			_, _, _, err := codec.Encode(b.Context(), source, work, options, func() error {
				verifyStart = time.Now()
				return nil
			})
			benchCheck(b, err)
			encoding += verifyStart.Sub(start)
			verifying += time.Since(verifyStart)
		}
		reportBatchPhase(b, "encode", encoding)
		reportBatchPhase(b, "verify", verifying)
	})
	b.Run("compression-settlement", func(b *testing.B) {
		// A published output still needs verification and library registration.
		// Preparing the interrupted checkpoint and its bytes is outside the timer.
		data := bytes.Repeat([]byte{0xa5}, 32<<20)
		published := fileops.CompressionPublisher{}
		for b.Loop() {
			b.StopTimer()
			st, source, ids := fileBatchFixture(b, 1, ".png", []byte("source"), false)
			destination := filepath.Join(source, "published.png")
			benchCheck(b, os.WriteFile(destination, data, 0o600))
			digest, size, err := fileops.FileDigest(b.Context(), destination)
			benchCheck(b, err)
			run, err := st.SaveCompressionPlan(b.Context(), core.DefaultCompressionOptions(), []core.CompressionJob{
				{AssetID: ids[0], From: filepath.Join(source, "0000.png"), To: destination, State: core.CompressionCommitting},
			})
			benchCheck(b, err)
			rows, err := st.CompressionJobs(b.Context(), run)
			benchCheck(b, err)
			j := rows[0]
			j.OutputDigest, j.OutputSize = digest, size
			benchCheck(b, st.SetCompressionJob(b.Context(), j))
			published.Store = st
			b.StartTimer()
			benchCheck(b, published.Settle(b.Context(), j))
			b.StopTimer()
			saved, err := st.CompressionJob(b.Context(), j.ID)
			benchCheck(b, err)
			if saved.State != core.CompressionDone || saved.OutputAssetID == 0 {
				b.Fatalf("settlement: %+v", saved)
			}
			b.StartTimer()
		}
		b.SetBytes(int64(len(data)))
	})
	b.Run("settled-compression-journal", func(b *testing.B) {
		st, source, ids := fileBatchFixture(b, 1, ".png", nil, false)
		jobs := make([]core.CompressionJob, core.CompressionMaxInputs)
		for i := range jobs {
			jobs[i] = core.CompressionJob{AssetID: ids[0], From: filepath.Join(source, fmt.Sprintf("%05d.png", i)), State: core.CompressionSkipped}
		}
		run, err := st.SaveCompressionPlan(b.Context(), core.DefaultCompressionOptions(), jobs)
		benchCheck(b, err)
		coordinator := compress.Coordinator{Store: st}
		for b.Loop() {
			benchCheck(b, coordinator.Analyse(b.Context(), run))
		}
	})
}

// BenchmarkOrganiseSelectedSource measures previews of a small folder while
// the Events list spans a large library. Each cold preview starts with an
// empty in-memory cache; the database stays on the same drive.
func BenchmarkOrganiseSelectedSource(b *testing.B) {
	const files = 128
	library := filepath.Join(b.TempDir(), "library.db")
	st, photos, _ := fileBatchLibrary(b, library, files, ".jpg", []byte("original media"), false)
	ctx := b.Context()
	sources, err := st.ListSources(ctx)
	benchCheck(b, err)
	background, err := st.AddSource(ctx, filepath.Join(filepath.Dir(photos), "background"))
	benchCheck(b, err)
	const photosPerDay = 20
	var items [100]store.IngestItem
	for start := 0; start < 100_000; start += len(items) {
		for i := range items {
			n := start + i
			path := filepath.Join(background.Path, fmt.Sprintf("%06d.jpg", n))
			items[i] = store.IngestItem{SourceID: background.ID, Path: path, Hash: []byte(path), Size: 64 << 10,
				Kind: core.KindPhoto, Ext: ".jpg", TakenAt: 1_700_000_000 + int64(n/photosPerDay)*86400, DateFrom: core.DateFromFile}
		}
		_, err := st.Ingest(ctx, items[:])
		benchCheck(b, err)
	}
	for _, scheme := range []struct{ name, text string }{
		{"date", "{Year}/{Month}/{Name}"}, {"event", fileops.DefaultTemplate},
	} {
		b.Run(scheme.name, func(b *testing.B) {
			preview := func(service *LibraryService) {
				b.Helper()
				plan, err := service.PlanOrganise(b.Context(), scheme.text, sources[0].ID)
				benchCheck(b, err)
				if len(plan.Moves) != files || plan.Moves[files-1].State != core.MovePlanned {
					b.Fatalf("preview did not plan %d files: %d moves", files, len(plan.Moves))
				}
			}
			b.Run("cold", func(b *testing.B) {
				for b.Loop() {
					b.StopTimer()
					reopened, err := store.Open(library)
					benchCheck(b, err)
					service := NewLibraryService(reopened, nil, nil, nil)
					b.StartTimer()
					preview(service)
					b.StopTimer()
					benchCheck(b, reopened.Close())
					b.StartTimer()
				}
			})
			b.Run("warm", func(b *testing.B) {
				service := NewLibraryService(st, nil, nil, nil)
				preview(service)
				for b.Loop() {
					preview(service)
				}
			})
		})
	}
}

// BenchmarkOrganiseCollisions includes a disk-only sidecar and repeated
// names from independent folders. Planning and journalling are both measured.
func BenchmarkOrganiseCollisions(b *testing.B) {
	const files = 1024
	st, source, _ := fileBatchFixture(b, files, ".jpg", []byte("original media"), true)
	destination := filepath.Join(source, "2023")
	benchCheck(b, os.Mkdir(destination, 0o700))
	benchCheck(b, os.WriteFile(filepath.Join(destination, "photo.jpg.xmp"), []byte("existing sidecar"), 0o600))
	service := NewLibraryService(st, nil, nil, nil)
	for b.Loop() {
		plan, err := service.PlanOrganise(b.Context(), "{Year}/{Name}", 0)
		benchCheck(b, err)
		if len(plan.Moves) != files || plan.Renamed != files ||
			filepath.Base(plan.Moves[files-1].To) != "photo (1025).jpg" {
			b.Fatalf("planned %d moves, %d with a suffix", len(plan.Moves), plan.Renamed)
		}
	}
}

// benchmarkConvertedExport publishes 24 JPEG copies through the runner. The
// render decodes and encodes a 3072 x 2048 JPEG in place of the media cache's
// render, so it measures the runner and the encoder's share of a conversion.
func benchmarkConvertedExport(b *testing.B) {
	const files = 24
	pixels := image.NewNRGBA(image.Rect(0, 0, 3072, 2048))
	for y := range 2048 {
		for x := range 3072 {
			pixels.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: uint8(x ^ y), A: 255})
		}
	}
	var rendered bytes.Buffer
	benchCheck(b, jpeg.Encode(&rendered, pixels, &jpeg.Options{Quality: 92}))
	render := func(_ context.Context, _ core.ExportJob, out io.Writer) error {
		im, err := jpeg.Decode(bytes.NewReader(rendered.Bytes()))
		if err != nil {
			return err
		}
		return jpeg.Encode(out, im, &jpeg.Options{Quality: 90})
	}
	var running time.Duration
	for b.Loop() {
		b.StopTimer()
		st, _, ids := fileBatchFixture(b, files, ".jpg", rendered.Bytes(), true)
		service := NewLibraryService(st, nil, nil, nil)
		destination := batchFolder(b, batchExportsEnv)
		plan, err := service.PlanExport(b.Context(), ids, destination, core.ExportOptions{Format: core.ExportJPEG, Side: 4096, Quality: 90, Frame: -1})
		benchCheck(b, err)
		runner := fileops.ExportRunner{Store: st, Render: render}
		b.StartTimer()
		start := time.Now()
		benchCheck(b, runner.Run(b.Context(), plan[0].Batch))
		running += time.Since(start)
		b.StopTimer()
		rows, err := st.ExportJobs(b.Context(), plan[0].Batch)
		benchCheck(b, err)
		for _, row := range rows {
			if row.State != core.ExportDone {
				b.Fatalf("export failed: %s", row.Error)
			}
		}
		benchCheck(b, service.ServiceShutdown())
		b.StartTimer()
	}
	reportBatchPhase(b, "convert-and-publish", running)
}

// benchmarkCompressionBatch measures planning, analysis and publication of
// twelve same-format sources with the given thread budget.
func benchmarkCompressionBatch(b *testing.B, format string, threads int) {
	b.Helper()
	const files = 12
	codec, raw := compressionBatchFixture(b, format)
	options := core.DefaultCompressionOptions()
	options.Threads = threads
	var planning, analysing, committing time.Duration
	var candidates int64
	for b.Loop() {
		b.StopTimer()
		st, _, ids := fileBatchFixture(b, files, format, raw, false)
		coordinator := compress.Coordinator{Store: st, Root: filepath.Join(b.TempDir(), "candidates"), Codec: codec}
		input := make([]core.CompressionInput, len(ids))
		for i, id := range ids {
			input[i].AssetID = id
		}
		b.StartTimer()
		start := time.Now()
		run, err := coordinator.Plan(b.Context(), input, "", options)
		planning += time.Since(start)
		benchCheck(b, err)
		start = time.Now()
		benchCheck(b, coordinator.Analyse(b.Context(), run))
		analysing += time.Since(start)
		b.StopTimer()
		rows, err := st.CompressionJobs(b.Context(), run)
		benchCheck(b, err)
		selected := make([]int64, 0, len(rows))
		for _, row := range rows {
			if row.State != core.CompressionReady {
				b.Fatalf("candidate: %s (%s)", row.State, row.Reason)
			}
			selected = append(selected, row.ID)
			candidates += row.Size + row.OutputSize
		}
		b.StartTimer()
		start = time.Now()
		benchCheck(b, coordinator.Commit(b.Context(), run, selected))
		committing += time.Since(start)
		rows, err = st.CompressionJobs(b.Context(), run)
		benchCheck(b, err)
		for _, row := range rows {
			if row.State != core.CompressionDone {
				b.Fatalf("publication: %s (%s)", row.State, row.Reason)
			}
		}
	}
	reportBatchPhase(b, "plan", planning)
	reportBatchPhase(b, "encode-and-verify", analysing)
	reportBatchPhase(b, "publish", committing)
	b.ReportMetric(float64(candidates)/float64(b.N), "review-bytes")
	b.SetBytes(int64(files * len(raw)))
}

// compressionBatchFixture encodes one uncompressed PNG or one baseline JPEG
// that the compatible mode can make smaller.
func compressionBatchFixture(b *testing.B, format string) (codec compress.Codec, data []byte) {
	b.Helper()
	runtime, err := filepath.Abs(filepath.Join("..", "deps", "runtime"))
	benchCheck(b, err)
	codec = compress.Codec{Runtime: runtime}
	if !codec.Available(b.Context()) {
		b.Skip("the bundled compression tools are unavailable")
	}
	size := 512
	if format == ".jpg" {
		size = 2048
	}
	pixels := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			pixels.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 91, A: 255})
		}
	}
	var encoded bytes.Buffer
	if format == ".jpg" {
		benchCheck(b, jpeg.Encode(&encoded, pixels, &jpeg.Options{Quality: 92}))
	} else {
		encoder := png.Encoder{CompressionLevel: png.NoCompression}
		benchCheck(b, encoder.Encode(&encoded, pixels))
	}
	return codec, encoded.Bytes()
}

func fileBatchFixture(b *testing.B, n int, extension string, data []byte, repeatedName bool) (st *store.Store, photos string, ids []int64) {
	b.Helper()
	return fileBatchLibrary(b, filepath.Join(b.TempDir(), "library.db"), n, extension, data, repeatedName)
}

// fileBatchLibrary writes n photos and opens a library of them at database.
func fileBatchLibrary(b *testing.B, database string, n int, extension string, data []byte, repeatedName bool) (st *store.Store, photos string, ids []int64) {
	b.Helper()
	photos = filepath.Join(batchFolder(b, batchPhotosEnv), "photos")
	benchCheck(b, os.Mkdir(photos, 0o700))
	st, err := store.Open(database)
	benchCheck(b, err)
	b.Cleanup(func() { benchCheck(b, st.Close()) })
	source, err := st.AddSource(b.Context(), photos)
	benchCheck(b, err)
	items := make([]store.IngestItem, n)
	ids = make([]int64, n)
	for i := range n {
		path := filepath.Join(photos, fmt.Sprintf("%04d%s", i, extension))
		if repeatedName {
			folder := filepath.Join(photos, fmt.Sprintf("%04d", i))
			benchCheck(b, os.Mkdir(folder, 0o700))
			path = filepath.Join(folder, "photo"+extension)
		}
		benchCheck(b, os.WriteFile(path, data, 0o600))
		info, err := os.Stat(path)
		benchCheck(b, err)
		items[i] = store.IngestItem{SourceID: source.ID, Path: path, Hash: []byte(path), Size: info.Size(), MTime: info.ModTime().UnixNano(),
			Kind: core.KindPhoto, Ext: extension, TakenAt: 1_700_000_000, DateFrom: core.DateFromFile}
		ids[i] = int64(i + 1)
	}
	_, err = st.Ingest(b.Context(), items)
	benchCheck(b, err)
	return st, photos, ids
}

func reportBatchPhase(b *testing.B, name string, elapsed time.Duration) {
	b.Helper()
	b.ReportMetric(float64(elapsed)/float64(b.N)/float64(time.Millisecond), "ms/"+name)
}

func benchCheck(b *testing.B, err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}
