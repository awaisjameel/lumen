package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"lumen/internal/core"
)

func BenchmarkSearchStore(b *testing.B) {
	for _, count := range []int{100_000, 300_000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			ctx := b.Context()
			st, err := Open(filepath.Join(b.TempDir(), "search.db"))
			mustBench(b, err)
			b.Cleanup(func() { st.Close() })
			mustBench(b, st.tx(ctx, func(tx *sql.Tx) error {
				if err := markKeptCountsForChange(ctx, tx, int64(count)); err != nil {
					return err
				}
				for _, q := range []string{
					fmt.Sprintf(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<%d)
						INSERT INTO assets(id,content_hash,kind,ext,taken_at,added_at,width,height,thumb_version)
						SELECT x,printf('p%%016x',x),CASE WHEN x%%10=0 THEN 'video' ELSE 'photo' END,'.jpg',x/2,0,1024,768,1 FROM n`, count),
					`INSERT INTO people(id,name,created_at) VALUES (1,'Ali',0)`,
					`INSERT INTO faces(asset_id,x,y,w,h,score,sharpness,yaw,model,vec,person_id,assigned_by)
						SELECT id,0.1,0.1,0.2,0.2,0.9,20,0,'probe',zeroblob(512),1,'manual' FROM assets WHERE id%101=1`,
					`INSERT INTO asset_jobs(asset_id,stage,status,updated_at,kind)
						SELECT id,'embedding','pending',0,kind FROM assets WHERE id%10<6
						UNION ALL SELECT id,'faces','waiting',0,kind FROM assets WHERE id%10<4
						UNION ALL SELECT id,'ocr','waiting',0,kind FROM assets WHERE id%10=3`,
					`INSERT INTO ocr_text(asset_id,model,text) SELECT id,'probe',CASE WHEN id%111=1 THEN 'rare boarding receipt' ELSE 'boarding receipt' END
						FROM assets WHERE id%10 NOT IN (0,3) AND id%2=1`,
					`INSERT INTO settings(key,value) VALUES ('ocr_enabled','1')`,
					`UPDATE assets SET hidden=1 WHERE id%100=0`,
				} {
					if _, err := tx.ExecContext(ctx, q); err != nil {
						return err
					}
				}
				return nil
			}))
			named, err := st.PeopleAssets(ctx, [][]int64{{1}})
			mustBench(b, err)
			ids := make([]int64, 2000)
			for i := range ids {
				ids[i] = int64((i*131071)%count + 1)
			}
			stages := []core.Stage{core.StageEmbedding, core.StageFaces, core.StageOCR}
			for _, tc := range []struct {
				name string
				run  func() error
			}{
				{"PendingSingle", func() error { return errOf(st.CountPending(ctx, stages[0])) }},
				{"PendingMulti", func() error { return errOf(st.CountPending(ctx, stages...)) }},
				{"PeopleIDs", func() error { return errOf(st.PeopleAssets(ctx, [][]int64{{1}})) }},
				{"OCRBroad", func() error { return errOf(st.TextMatches(ctx, "boarding receipt", 1000)) }},
				{"OCRRare", func() error { return errOf(st.TextMatches(ctx, "rare boarding", 1000)) }},
				{"OCRPeople", func() error { return errOf(st.TextMatchesAmong(ctx, "boarding receipt", 1000, named)) }},
				{"GridItems2000", func() error { return errOf(st.GridItems(ctx, ids)) }},
			} {
				b.Run(tc.name, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						mustBench(b, tc.run())
					}
				})
			}
		})
	}
}
