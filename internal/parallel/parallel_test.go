package parallel

import (
	"context"
	"errors"
	"iter"
	"sync/atomic"
	"testing"
	"time"
)

func TestForCallsEachIndexOnce(t *testing.T) {
	for _, workers := range []int{0, 1, 3, 64} {
		for _, n := range []int{0, 1, 2, 100} {
			seen := make([]atomic.Int32, n)
			For(context.Background(), n, workers, func(i int) { seen[i].Add(1) })
			for i := range seen {
				if c := seen[i].Load(); c != 1 {
					t.Fatalf("workers %d, n %d: index %d called %d times", workers, n, i, c)
				}
			}
		}
	}
}

func TestForStopsStartingWhenCancelled(t *testing.T) {
	for _, workers := range []int{1, 4} {
		ctx, cancel := context.WithCancel(context.Background())
		var calls atomic.Int32
		For(ctx, 1000, workers, func(int) {
			if calls.Add(1) == 10 {
				cancel()
			}
		})
		// A worker may take an index or two before the feeder sees the
		// cancellation, but far from all of them.
		if c := calls.Load(); c < 10 || c >= 100 {
			t.Errorf("workers %d: %d calls after cancelling at the 10th", workers, c)
		}
	}
}

func items(n, failAt int) iter.Seq2[int, error] {
	return func(yield func(int, error) bool) {
		for i := range n {
			if i == failAt {
				yield(0, errSequence)
				return
			}
			if !yield(i, nil) {
				return
			}
		}
	}
}

var (
	errSequence = errors.New("the sequence failed")
	errCall     = errors.New("a call failed")
)

func TestEachRunsUpToItsWorkersAtOnce(t *testing.T) {
	for _, workers := range []int{1, 3} {
		var running, most atomic.Int32
		var seen [12]atomic.Int32
		err := Each(t.Context(), items(len(seen), -1), workers, func(_ context.Context, i int) error {
			now := running.Add(1)
			for {
				old := most.Load()
				if now <= old || most.CompareAndSwap(old, now) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			seen[i].Add(1)
			running.Add(-1)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for i := range seen {
			if c := seen[i].Load(); c != 1 {
				t.Fatalf("workers %d: item %d called %d times", workers, i, c)
			}
		}
		if m := most.Load(); m != int32(workers) {
			t.Errorf("workers %d: at most %d calls ran together", workers, m)
		}
	}
}

func TestEachReturnsTheFirstFailureAfterTheRunningCallsStop(t *testing.T) {
	for _, workers := range []int{1, 4} {
		started := make(chan struct{})
		var calls, cancelled atomic.Int32
		err := Each(t.Context(), items(1000, -1), workers, func(ctx context.Context, i int) error {
			calls.Add(1)
			switch {
			case workers > 1 && i == 0:
				close(started)
				<-ctx.Done() // the other call's failure cancels this one
				cancelled.Add(1)
				return ctx.Err()
			case workers > 1 && i == 1:
				<-started
				return errCall
			case workers == 1 && i == 5:
				return errCall
			}
			return nil
		})
		if !errors.Is(err, errCall) {
			t.Fatalf("workers %d: %v, want the call's failure", workers, err)
		}
		if c := calls.Load(); c >= 100 {
			t.Errorf("workers %d: %d calls after one failed", workers, c)
		}
		if workers == 1 && calls.Load() != 6 {
			t.Errorf("one worker made %d calls, want it to stop at the failure", calls.Load())
		}
		if workers > 1 && cancelled.Load() != 1 {
			t.Errorf("workers %d: the running call was not cancelled", workers)
		}
	}
}

func TestEachStopsAtASequenceFailure(t *testing.T) {
	for _, workers := range []int{1, 4} {
		var calls atomic.Int32
		err := Each(t.Context(), items(100, 10), workers, func(context.Context, int) error {
			calls.Add(1)
			return nil
		})
		// Items handed out before the failure may be skipped by then.
		if !errors.Is(err, errSequence) || calls.Load() > 10 || workers == 1 && calls.Load() != 10 {
			t.Fatalf("workers %d: %v after %d calls, want the sequence's failure after at most 10", workers, err, calls.Load())
		}
	}
}

func TestEachReportsItsContextEnding(t *testing.T) {
	for _, workers := range []int{1, 4} {
		ctx, cancel := context.WithCancel(t.Context())
		var calls atomic.Int32
		err := Each(ctx, items(1000, -1), workers, func(context.Context, int) error {
			if calls.Add(1) == 10 {
				cancel()
			}
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("workers %d: %v, want the context's cancellation", workers, err)
		}
		if c := calls.Load(); c >= 100 {
			t.Errorf("workers %d: %d calls after cancelling at the 10th", workers, c)
		}
	}
}

func TestValuesYieldsAListInOrderAndStopsWhenAsked(t *testing.T) {
	var got []string
	for item, err := range Values([]string{"a", "b", "c"}) {
		if err != nil {
			t.Fatal(err)
		}
		if got = append(got, item); len(got) == 2 {
			break
		}
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("yielded %q, want a then b", got)
	}
}
