package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"lumen/internal/core"
)

// libraryBefore makes a library at path as it was before the named migration,
// for a test to fill and Open to upgrade.
func libraryBefore(t *testing.T, path, migration string) *sql.DB {
	t.Helper()
	db, err := sql.Open(driverName, path+"?_foreign_keys=1")
	check(t, err)
	t.Cleanup(func() { _ = db.Close() })
	names, err := migrationFS.ReadDir("migrations")
	check(t, err)
	for _, name := range names {
		if name.Name() >= migration {
			break
		}
		body, err := migrationFS.ReadFile("migrations/" + name.Name())
		check(t, err)
		check(t, errOf(db.ExecContext(t.Context(), string(body))))
	}
	return db
}

func TestTheHigherTagConfidenceReachesOlderLibrariesUnlessItWouldShowHiddenPhotos(t *testing.T) {
	const thing, album = `INSERT INTO blocks(kind, target_id, mode, name, created_at) VALUES ('tag', 1, 'photos', 'Beach', 0);`,
		`INSERT INTO albums(id, name, kind, rule_json, created_at) VALUES (1, 'Trips', 'smart', '{"tag":1}', 0);
		INSERT INTO blocks(kind, target_id, mode, name, created_at) VALUES ('album', 1, 'photos', 'Trips', 0);`
	for name, tc := range map[string]struct {
		setup string
		want  float64
		count int // photos of the Thing, at 0.03, 0.04 and 0.9
	}{
		"nothing chosen":    {"", core.TagConfidenceDefault, 1},
		"a chosen one":      {`INSERT INTO settings(key, value) VALUES ('tag_confidence', '0.035');`, 0.035, 2},
		"a hidden thing":    {thing, 0.02, 0},
		"a hidden album":    {album, 0.02, 0},
		"hidden and chosen": {thing + `INSERT INTO settings(key, value) VALUES ('tag_confidence', '0.035');`, 0.035, 0},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, path := t.Context(), filepath.Join(t.TempDir(), "library.db")
			db := libraryBefore(t, path, "0044")
			check(t, errOf(db.ExecContext(ctx, `INSERT INTO tags(id, name, kind, created_at) VALUES (1, 'Beach', 'auto', 0);
				INSERT INTO assets(id, content_hash, kind, ext, taken_at, added_at, thumb_version)
				VALUES (1, 'a', 'photo', '.jpg', 1, 0, 1), (2, 'b', 'photo', '.jpg', 2, 0, 1), (3, 'c', 'photo', '.jpg', 3, 0, 1);
				INSERT INTO asset_tags(asset_id, tag_id, source, score) VALUES (1, 1, 'ai', 0.03), (2, 1, 'ai', 0.04), (3, 1, 'ai', 0.9);
				`+tc.setup+`PRAGMA user_version = 43`)))
			check(t, db.Close())
			st, err := Open(path)
			check(t, err)
			defer func() { check(t, st.Close()) }()
			got, err := st.Float(ctx, core.SettingTagConfidence, core.TagConfidenceDefault)
			check(t, err)
			if got != tc.want {
				t.Errorf("confidence = %g, want %g", got, tc.want)
			}
			var n int
			check(t, st.r.QueryRowContext(ctx, "SELECT n FROM tag_counts WHERE tag_id = 1").Scan(&n))
			if n != tc.count {
				t.Errorf("the Thing counts %d photos, want %d", n, tc.count)
			}
			assertBlockedOracle(ctx, t, st.r)
		})
	}
}

func TestAISettingsAreHeldToTheirChoices(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	grouping := func() core.FaceGrouping {
		t.Helper()
		g, err := st.FaceGrouping(ctx)
		check(t, err)
		return g
	}
	breadth := func() core.SearchBreadth {
		t.Helper()
		b, err := st.SearchBreadth(ctx)
		check(t, err)
		return b
	}
	defaults := core.FaceGrouping{Match: core.FaceMatchDefault, Clarity: core.FaceClarityBalanced, MinPhotos: core.PersonMinPhotosDefault}
	if g, b := grouping(), breadth(); g != defaults || b != core.SearchBalanced {
		t.Errorf("a new library groups by %+v and searches %s", g, b)
	}
	for set, want := range map[int]int{-5: core.FaceMatchMin, 40: 40, 1000: core.FaceMatchMax} {
		check(t, st.SetFaceMatch(ctx, set))
		if got := grouping().Match; got != want {
			t.Errorf("matching set to %d reads %d, want %d", set, got, want)
		}
	}
	check(t, st.SetFaceClarity(ctx, core.FaceClarityStrict))
	check(t, st.SetSearchBreadth(ctx, core.SearchBroad))
	if g, b := grouping(), breadth(); g.Clarity != core.FaceClarityStrict || b != core.SearchBroad {
		t.Errorf("chosen clarity and breadth read %s and %s", g.Clarity, b)
	}
	check(t, st.SetFaceClarity(ctx, "blurred"))
	check(t, st.SetSearchBreadth(ctx, "everything"))
	if g, b := grouping(), breadth(); g.Clarity != core.FaceClarityBalanced || b != core.SearchBalanced {
		t.Errorf("unknown clarity and breadth read %s and %s, want the defaults", g.Clarity, b)
	}
	// Edited by hand.
	check(t, st.SetInt(ctx, core.SettingFaceMatch, 400))
	check(t, st.setSetting(ctx, core.SettingFaceClarity, "blurred"))
	check(t, st.setSetting(ctx, core.SettingSearchBreadth, "everything"))
	if g, b := grouping(), breadth(); g != defaults || b != core.SearchBalanced {
		t.Errorf("impossible values read %+v and %s, want the defaults", g, b)
	}
}

// Nine photos of nine people, each made by the AI; the user then has a say in
// all but the last two.
func TestAStricterMatchLetsGoOnlyOfPeopleTheUserHasNoSayIn(t *testing.T) {
	st, ctx := openTest(t), t.Context()
	src, err := st.AddSource(ctx, `C:\Photos`)
	check(t, err)
	const count = 9
	var items []IngestItem
	for i := range count {
		name := string(rune('a' + i))
		items = append(items, item(src.ID, `C:\Photos\`+name+`.jpg`, name))
	}
	check(t, errOf(st.Ingest(ctx, items)))
	jobs, err := st.PendingJobs(ctx, core.StageMetadata, nil, count)
	check(t, err)
	var found []FaceResult
	var thumbs []ThumbResult
	for _, job := range jobs {
		found = append(found, FaceResult{AssetID: job.AssetID, Faces: []DetectedFace{face(0.1, 1)}})
		thumbs = append(thumbs, ThumbResult{AssetID: job.AssetID})
	}
	check(t, st.SaveFaces(ctx, "f1", "f1", found))
	check(t, st.SaveThumbnails(ctx, "t1", thumbs))
	var ids [][]int64
	for _, job := range jobs {
		ids = append(ids, []int64{facesOf(t, st, job.AssetID)[0].ID})
	}
	check(t, st.ApplyClusters(ctx, ClusterChanges{NewPeople: ids}))
	var people []int64
	for _, job := range jobs {
		people = append(people, facesOf(t, st, job.AssetID)[0].Person)
	}
	check(t, st.NamePerson(ctx, people[0], "Sara"))
	check(t, st.SetPersonCover(ctx, people[1], ids[1][0]))
	check(t, errOf(st.SetBlock(ctx, core.BlockPerson, people[2], "", core.BlockPhotos)))
	check(t, errOf(st.CreateAlbum(ctx, "Them", core.AlbumSmart, core.AlbumRule{Person: people[3]}, nil)))
	check(t, errOf(st.w.ExecContext(ctx, "UPDATE people SET is_me = 1 WHERE id = ?", people[4])))
	check(t, errOf(st.w.ExecContext(ctx, "UPDATE faces SET assigned_by = 'user' WHERE id = ?", ids[5][0])))
	check(t, errOf(st.w.ExecContext(ctx, "INSERT INTO face_rejections(face_id, person_id) VALUES (?, ?)", ids[6][0], people[0])))

	placed := func() (kept []int64) {
		t.Helper()
		for i, job := range jobs {
			var person sql.NullInt64
			check(t, st.r.QueryRowContext(ctx, "SELECT person_id FROM faces WHERE asset_id = ?", job.AssetID).Scan(&person))
			if person.Valid && person.Int64 != people[i] {
				t.Fatalf("face %d moved from %d to %d", i, people[i], person.Int64)
			}
			if person.Valid {
				kept = append(kept, people[i])
			}
		}
		return kept
	}
	dissolve := func(match int, clarity core.FaceClarity, want bool) {
		t.Helper()
		got, err := st.DissolveAutoPeople(ctx, core.FaceGrouping{Match: match, Clarity: clarity})
		check(t, err)
		if got != want {
			t.Fatalf("dissolving at %d and %s = %v, want %v", match, clarity, got, want)
		}
	}
	dissolve(20, core.FaceClarityRelaxed, false) // looser: people can only grow
	if got := placed(); !slices.Equal(got, people) {
		t.Fatalf("a looser match left %v of %v", got, people)
	}
	dissolve(30, core.FaceClarityRelaxed, true)
	if got := placed(); !slices.Equal(got, people[:7]) {
		t.Fatalf("a stricter match left %v, want those the user has a say in, %v", got, people[:7])
	}
	var gone int
	check(t, st.r.QueryRowContext(ctx, "SELECT count(*) FROM people WHERE id IN (?, ?)", people[7], people[8]).Scan(&gone))
	if gone != 0 {
		t.Errorf("%d people without a face remain", gone)
	}
	check(t, st.read(ctx, func(tx *sql.Tx) error { compareKeptCounts(ctx, t, tx); return nil }))
	// It happens once: whoever is found now was found with the new choice.
	check(t, st.ApplyClusters(ctx, ClusterChanges{NewPeople: ids[7:8]}))
	dissolve(30, core.FaceClarityRelaxed, false)
	dissolve(30, core.FaceClarityStrict, true)
}
