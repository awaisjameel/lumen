package store

import (
	"context"
	"database/sql"
	"iter"
	"strings"
)

// Public journal reads check the assets of each row by primary key. Building
// a list of every visible asset would scan the library even for one outcome.
var journalSourceVisible = visibleAssetID("j.asset_id")

// Journal readers release their SQLite snapshot before the caller handles a
// row, since the filesystem work can take a while and writes its own checkpoints.
const journalPageSize = 128

// Plan rows are wide. At 64 rows even the widest plan's 13 columns fit
// within SQLite's older 999-parameter limit.
const journalInsertSize = 64

// insertJournalRows writes a plan in input order within its caller's
// transaction. It reuses the full-page statement and leaves the final
// partial page at its actual length.
func insertJournalRows[T any](ctx context.Context, tx *sql.Tx, rows []T, insert, values string,
	bind func([]any, int, *T) ([]any, error)) error {
	if len(rows) == 0 {
		return nil
	}
	statement := func(n int) string { return insert + values + strings.Repeat(", "+values, n-1) }
	var full *sql.Stmt
	if len(rows) >= 2*journalInsertSize {
		var err error
		full, err = tx.PrepareContext(ctx, statement(journalInsertSize))
		if err != nil {
			return err
		}
		defer full.Close()
	}
	args := make([]any, 0, min(len(rows), journalInsertSize)*strings.Count(values, "?"))
	for start := 0; start < len(rows); start += journalInsertSize {
		end := min(start+journalInsertSize, len(rows))
		args = args[:0]
		for i := start; i < end; i++ {
			var err error
			args, err = bind(args, i, &rows[i])
			if err != nil {
				return err
			}
		}
		var err error
		if full != nil && end-start == journalInsertSize {
			_, err = full.ExecContext(ctx, args...)
		} else {
			_, err = tx.ExecContext(ctx, statement(end-start), args...)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func journalEntries[T any, K int | int64](after K, key func(T) K, read func(K) ([]T, error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		cursor := after
		for {
			page, err := read(cursor)
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			for _, entry := range page {
				if !yield(entry, nil) {
					return
				}
			}
			if len(page) < journalPageSize {
				return
			}
			cursor = key(page[len(page)-1])
		}
	}
}
