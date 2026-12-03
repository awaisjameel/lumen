package store

import (
	"fmt"
	"testing"

	"lumen/internal/core"
)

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
	check(t, st.FinishCompressionAnalysis(ctx, run))
	summary, err := st.CompressionRun(ctx, run)
	check(t, err)
	if seen != len(jobs)-1 || summary.State != core.CompressionReady {
		t.Fatalf("analysed %d of %d and finished %s", seen, len(jobs)-1, summary.State)
	}
}
