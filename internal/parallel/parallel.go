// Package parallel spreads loops over goroutines.
package parallel

import (
	"context"
	"iter"
	"sync"
)

// For calls fn(0..n-1) on up to workers goroutines, handing out indexes as
// workers free up (so uneven calls balance out), and returns once every
// call has. If ctx ends, calls not yet started are skipped; those running
// finish.
func For(ctx context.Context, n, workers int, fn func(i int)) {
	indexes := func(yield func(int, error) bool) {
		for i := range n {
			if !yield(i, nil) {
				return
			}
		}
	}
	_ = Each(ctx, indexes, min(workers, n), func(_ context.Context, i int) error {
		fn(i)
		return nil
	})
}

// Values yields items in order, for Each to hand out a list already read.
func Values[T any](items []T) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for _, item := range items {
			if !yield(item, nil) {
				return
			}
		}
	}
}

// Each calls fn for every item seq yields, on up to workers goroutines,
// handing items out in order as workers free up, and returns once every call
// has. seq is read on the caller's goroutine, so it may page through a
// database without being shared. One worker calls fn on the caller's
// goroutine too.
//
// The first error, from seq or a call, stops Each handing out items and
// cancels the context the running calls were given; Each returns it once
// they have finished. If ctx ends first, calls not yet started are skipped
// and Each returns ctx.Err().
func Each[T any](ctx context.Context, seq iter.Seq2[T, error], workers int, fn func(context.Context, T) error) error {
	if workers <= 1 {
		for item, err := range seq {
			if err == nil {
				err = ctx.Err()
			}
			if err == nil {
				err = fn(ctx, item)
			}
			if err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	var first error
	var once sync.Once
	fail := func(err error) {
		once.Do(func() {
			first = err
			cancel()
		})
	}
	items := make(chan T)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for item := range items {
				if work.Err() != nil { // an item handed out as work ended is skipped too
					continue
				}
				if err := fn(work, item); err != nil {
					fail(err)
				}
			}
		})
	}
feed:
	for item, err := range seq {
		if err != nil {
			fail(err)
			break
		}
		select {
		case items <- item:
		case <-work.Done():
			break feed
		}
	}
	close(items)
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}
