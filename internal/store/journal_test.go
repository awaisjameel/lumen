package store

import (
	"fmt"
	"slices"
	"testing"

	"lumen/internal/core"
)

func BenchmarkSaveFilePlans(b *testing.B) {
	for _, n := range []int{1, 10_000} {
		moves := make([]OrganiseMove, n)
		exports := make([]core.ExportJob, n)
		compressions := make([]core.CompressionJob, n)
		for i := range n {
			from := fmt.Sprintf(`C:\Photos\Originals\%05d.jpg`, i)
			to := fmt.Sprintf(`C:\Photos\Copies\%05d.jpg`, i)
			mtime := int64(1_730_000_000_000_000_000) + int64(i)
			moves[i] = OrganiseMove{FileID: 1, AssetID: 1, Root: `C:\Photos`, From: from, To: to, Size: 64 << 10, MTime: mtime, State: core.MovePlanned}
			exports[i] = core.ExportJob{AssetID: 1, From: from, To: to, Size: 64 << 10, MTime: mtime, Options: core.ExportOptions{Format: core.ExportOriginal}}
			compressions[i] = core.CompressionJob{AssetID: 1, From: from, To: to, Size: 64 << 10, MTime: mtime, State: core.CompressionPlanned}
		}
		b.Run(fmt.Sprintf("organise/%d", n), func(b *testing.B) {
			st := openBench(b)
			for b.Loop() {
				if _, err := st.SaveOrganisePlan(b.Context(), "{Year}/{Name}", moves); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("export/%d", n), func(b *testing.B) {
			st := openBench(b)
			seedFilePlanAsset(b, st)
			for b.Loop() {
				if _, err := st.SaveExportPlan(b.Context(), exports); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("compression/%d", n), func(b *testing.B) {
			st := openBench(b)
			seedFilePlanAsset(b, st)
			for b.Loop() {
				run, err := st.SaveCompressionPlan(b.Context(), core.DefaultCompressionOptions(), compressions)
				if err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				if _, err := st.w.ExecContext(b.Context(), "DELETE FROM compression_runs WHERE id = ?", run); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
		})
	}
}

func seedFilePlanAsset(tb testing.TB, st *Store) {
	tb.Helper()
	source, err := st.AddSource(tb.Context(), `C:\Photos`)
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := st.Ingest(tb.Context(), []IngestItem{item(source.ID, `C:\Photos\input.jpg`, "input")}); err != nil {
		tb.Fatal(err)
	}
}

func TestFilePlanWritesRollBackWhenALaterPageFails(t *testing.T) {
	const n = 2*journalInsertSize + 1

	t.Run("organise", func(t *testing.T) {
		st, ctx := openTest(t), t.Context()
		previous := []OrganiseMove{{AssetID: 1, From: "old.jpg", State: core.MovePlanned}}
		oldRun, err := st.SaveOrganisePlan(ctx, "{Name}", previous)
		check(t, err)
		moves := make([]OrganiseMove, n)
		for i := range moves {
			moves[i] = OrganiseMove{AssetID: 1, From: "new.jpg", State: core.MovePlanned}
		}
		moves[n-1].State = "invalid"
		failedRun, err := st.SaveOrganisePlan(ctx, "{Year}/{Name}", moves)
		if err == nil {
			t.Fatal("an invalid move was accepted")
		}
		saved, err := st.OrganiseMoves(ctx, oldRun, false)
		check(t, err)
		failed, err := st.OrganiseMoves(ctx, failedRun, false)
		check(t, err)
		if !slices.Equal(saved, previous) || len(failed) != 0 {
			t.Fatalf("the old preview or failed plan survived incorrectly: %v and %d partial rows", saved, len(failed))
		}
	})

	t.Run("export", func(t *testing.T) {
		st, ctx := openTest(t), t.Context()
		seedFilePlanAsset(t, st)
		previous := core.ExportJob{AssetID: 1, From: "old.jpg", To: "copy.jpg", Options: core.ExportOptions{Format: core.ExportOriginal}}
		jobs := make([]core.ExportJob, n)
		for i := range jobs {
			jobs[i] = previous
			jobs[i].To = fmt.Sprintf("copy-%d.jpg", i)
			jobs[i].Options.Frame = int64(i)
		}
		batch, err := st.SaveExportPlan(ctx, jobs)
		check(t, err)
		saved, err := st.ExportJobs(ctx, batch)
		check(t, err)
		if len(saved) != n {
			t.Fatalf("got %d jobs, want %d", len(saved), n)
		}
		for i, row := range saved {
			want := jobs[i]
			want.Batch, want.ID, want.State = batch, row.ID, core.ExportPlanned
			if row != want || (i > 0 && row.ID <= saved[i-1].ID) {
				t.Fatalf("job %d = %+v, want %+v in journal order", i, row, want)
			}
		}
		jobs[n-1].AssetID = 0
		if _, err := st.SaveExportPlan(ctx, jobs); err == nil {
			t.Fatal("a job without an asset was accepted")
		}
		rows, err := st.ExportJobs(ctx, 0)
		check(t, err)
		if !slices.Equal(rows, saved) {
			t.Fatalf("export journal changed after rollback: %d jobs found", len(rows))
		}
	})

	t.Run("compression", func(t *testing.T) {
		st, ctx := openTest(t), t.Context()
		seedFilePlanAsset(t, st)
		jobs := make([]core.CompressionJob, n)
		for i := range jobs {
			jobs[i] = core.CompressionJob{AssetID: 1, From: fmt.Sprintf("source-%d.jpg", i), State: core.CompressionPlanned}
		}
		jobs[n-1].From = jobs[0].From
		if _, err := st.SaveCompressionPlan(ctx, core.DefaultCompressionOptions(), jobs); err == nil {
			t.Fatal("a duplicate source was accepted")
		}
		var runs, rows int
		check(t, st.r.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM compression_runs), (SELECT count(*) FROM compression_jobs)").Scan(&runs, &rows))
		if runs != 0 || rows != 0 {
			t.Fatalf("the failed plan left %d runs and %d jobs", runs, rows)
		}
	})
}

func TestOrganiseWorkKeepsExecutionAndUndoOrderAcrossCheckpoints(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	moves := make([]OrganiseMove, 2*journalPageSize+1)
	for i := range moves {
		moves[i] = OrganiseMove{AssetID: 1, From: fmt.Sprintf(`C:\Photos\%d.jpg`, i), State: core.MovePlanned}
	}
	run, err := st.SaveOrganisePlan(ctx, "{Year}/{Name}", moves)
	check(t, err)
	count, err := st.CountOrganiseWork(ctx, run, core.MovePlanned)
	check(t, err)
	if count != len(moves) {
		t.Fatalf("planned count = %d, want %d", count, len(moves))
	}
	seq := 0
	for move, err := range st.OrganiseWork(ctx, run, core.MovePlanned, false) {
		check(t, err)
		seq++
		if move.Seq != seq {
			t.Fatalf("move = %d, want %d", move.Seq, seq)
		}
		check(t, st.SetOrganiseMove(ctx, run, move.Seq, core.MoveMoved, ""))
	}
	if seq != count {
		t.Fatalf("visited %d of %d moves", seq, count)
	}
	for move, err := range st.OrganiseWork(ctx, run, core.MoveMoved, true) {
		check(t, err)
		if move.Seq != seq {
			t.Fatalf("Undo move = %d, want %d", move.Seq, seq)
		}
		seq--
		// A collision leaves this outcome eligible for a later Undo.
		if move.Seq != journalPageSize+1 {
			check(t, st.SetOrganiseMove(ctx, run, move.Seq, core.MoveUndone, ""))
		}
	}
	count, err = st.CountOrganiseWork(ctx, run, core.MoveMoved)
	check(t, err)
	if seq != 0 || count != 1 {
		t.Fatalf("Undo ended at %d, with %d moved rows", seq, count)
	}
}

func TestCompressionAnalysisKeepsReviewedRowsAcrossPages(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	source, err := st.AddSource(ctx, `C:\Photos`)
	check(t, err)
	check(t, errOf(st.Ingest(ctx, []IngestItem{item(source.ID, `C:\Photos\input.jpg`, "input")})))
	jobs := make([]core.CompressionJob, 2*journalPageSize+2)
	for i := range jobs {
		jobs[i] = core.CompressionJob{AssetID: 1, From: fmt.Sprintf(`C:\Photos\%d.jpg`, i), To: fmt.Sprintf(`C:\Copies\%d.jpg`, i), State: core.CompressionFailed}
	}
	jobs[0].State = core.CompressionReady
	run, err := st.SaveCompressionPlan(ctx, core.DefaultCompressionOptions(), jobs)
	check(t, err)
	pending, err := st.CompressionAnalysisCount(ctx, run)
	check(t, err)
	if pending != len(jobs)-1 {
		t.Fatalf("counted %d rows to analyse, want %d", pending, len(jobs)-1)
	}
	seen := 0
	for job, err := range st.CompressionAnalysisJobs(ctx, run) {
		check(t, err)
		if job.State != core.CompressionFailed {
			t.Fatalf("analysis scheduled a %s row", job.State)
		}
		seen++
		job.State = core.CompressionSkipped
		check(t, st.SetCompressionJob(ctx, job))
	}
	pending, err = st.CompressionAnalysisCount(ctx, run)
	check(t, err)
	if pending != 0 {
		t.Fatalf("%d rows left to analyse after every row was settled", pending)
	}
	check(t, st.FinishCompressionAnalysis(ctx, run))
	summary, err := st.CompressionRun(ctx, run)
	check(t, err)
	if seen != len(jobs)-1 || summary.State != core.CompressionReady {
		t.Fatalf("analysed %d of %d and finished %s", seen, len(jobs)-1, summary.State)
	}
}
