package store

import "iter"

// Journal readers release their SQLite snapshot before the caller handles a
// row, since the filesystem work can take a while and writes its own checkpoints.
const journalPageSize = 128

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
