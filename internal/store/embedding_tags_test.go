package store

import (
	"database/sql"
	"slices"
	"testing"

	"lumen/internal/core"
)

func TestReplacingAITagsKeepsMatchingRowsAndUserDecisions(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	seedBlockedOracle(ctx, t, st)
	writeInTx(t, st, `INSERT INTO tags(id, name, kind, created_at) VALUES
		(3, 'Stale', 'manual', 0), (4, 'New', 'manual', 0),
		(5, 'User choice', 'manual', 0), (6, 'Rejected', 'manual', 0);
		INSERT INTO asset_tags(asset_id, tag_id, source, score) VALUES
		(3, 1, 'ai', 0.875), (3, 2, 'ai', 0.01), (3, 3, 'ai', 0.5),
		(3, 5, 'user', NULL), (3, 6, 'rejected', NULL);
		CREATE TRIGGER keep_matching_ai_tag_delete BEFORE DELETE ON asset_tags
		WHEN OLD.asset_id = 3 AND OLD.tag_id = 1 BEGIN SELECT RAISE(ABORT, 'deleted matching tag'); END;
		CREATE TRIGGER keep_matching_ai_tag_update BEFORE UPDATE ON asset_tags
		WHEN OLD.asset_id = 3 AND OLD.tag_id = 1 BEGIN SELECT RAISE(ABORT, 'updated matching tag'); END;`)
	check(t, errOf(st.SetBlock(ctx, core.BlockTag, 2, "", core.BlockPhotos)))
	visible, err := st.AssetVisible(ctx, 3, false)
	check(t, err)
	if !visible {
		t.Fatal("the initial score should be below the blocking threshold")
	}
	check(t, st.SaveEmbeddings(ctx, "m", "v", []EmbedResult{{AssetID: 3, Vec: []int8{1}, Scale: 1, Tags: []TagScore{
		{TagID: 1, Score: 0.875}, {TagID: 2, Score: 0.75}, {TagID: 2, Score: 0.005},
		{TagID: 4, Score: 0.5}, {TagID: 5, Score: 0.5}, {TagID: 6, Score: 0.5}, {TagID: 999, Score: 0.5},
	}}}))
	visible, err = st.AssetVisible(ctx, 3, false)
	check(t, err)
	if visible {
		t.Fatal("the new score should make the photo blocked")
	}
	type row struct {
		id     int64
		source string
		score  sql.NullFloat64
	}
	read := func() []row {
		t.Helper()
		rows, err := queryAll(ctx, st.r, func(r *sql.Rows) (tag row, err error) {
			err = r.Scan(&tag.id, &tag.source, &tag.score)
			return tag, err
		}, `SELECT tag_id, source, score FROM asset_tags WHERE asset_id = 3 ORDER BY tag_id`)
		check(t, err)
		return rows
	}
	user, rejected := row{id: 5, source: "user"}, row{id: 6, source: "rejected"}
	want := []row{
		{1, "ai", sql.NullFloat64{Float64: 0.875, Valid: true}},
		{2, "ai", sql.NullFloat64{Float64: 0.75, Valid: true}},
		{4, "ai", sql.NullFloat64{Float64: 0.5, Valid: true}},
		user, rejected,
	}
	if got := read(); !slices.Equal(got, want) {
		t.Fatalf("tags = %+v, want %+v", got, want)
	}
	writeInTx(t, st, "DROP TRIGGER keep_matching_ai_tag_delete; DROP TRIGGER keep_matching_ai_tag_update")
	check(t, st.ReplaceAITags(ctx, []AssetTagSet{{AssetID: 3}}))
	if got := read(); !slices.Equal(got, []row{user, rejected}) {
		t.Fatalf("empty replacement left tags %+v, want only the user's decisions", got)
	}
	visible, err = st.AssetVisible(ctx, 3, false)
	check(t, err)
	if !visible {
		t.Fatal("removing the AI tag should restore visibility")
	}
}

func TestSavingTheSameAITagsDoesNotDirtyXMP(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	seedBlockedOracle(ctx, t, st)
	check(t, st.SetXMP(ctx, true))
	result := EmbedResult{AssetID: 3, Vec: []int8{1}, Scale: 1, Tags: []TagScore{{TagID: 1, Score: 0.73}}}
	check(t, st.SaveEmbeddings(ctx, "m", "v", []EmbedResult{result}))
	revision := func() int64 {
		t.Helper()
		var n int64
		check(t, st.r.QueryRowContext(ctx, "SELECT value FROM xmp_revision WHERE id = 1").Scan(&n))
		return n
	}
	before := revision()
	result.Vec = []int8{2}
	check(t, st.SaveEmbeddings(ctx, "m", "v", []EmbedResult{result}))
	if after := revision(); after != before {
		t.Fatalf("XMP revision changed from %d to %d after saving identical tags", before, after)
	}
}

func TestReplacingAITagsKeepsEveryScoreAcrossWriteBatches(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	seedBlockedOracle(ctx, t, st)
	writeInTx(t, st, `WITH RECURSIVE n(x) AS (SELECT 3 UNION ALL SELECT x+1 FROM n WHERE x<130)
		INSERT INTO tags(id, name, kind, created_at) SELECT x, 'Label ' || x, 'manual', 0 FROM n`)
	want := make([]TagScore, 130)
	for i := range want {
		want[i] = TagScore{TagID: int64(i + 1), Score: float32(i) / 130}
	}
	input := append(slices.Clone(want), TagScore{TagID: 1, Score: 1})
	check(t, st.ReplaceAITags(ctx, []AssetTagSet{{AssetID: 3, Tags: input}}))
	got, err := queryAll(ctx, st.r, func(r *sql.Rows) (tag TagScore, err error) {
		err = r.Scan(&tag.TagID, &tag.Score)
		return tag, err
	}, `SELECT tag_id, score FROM asset_tags WHERE asset_id = 3 AND source = 'ai' ORDER BY tag_id`)
	check(t, err)
	if !slices.Equal(got, want) {
		t.Fatalf("tag replacement saved %d rows with different scores or IDs, want %d exact rows", len(got), len(want))
	}
}
