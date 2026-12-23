package index

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestCancelledModelAcquisitionDoesNotWaitForAnotherBatch(t *testing.T) {
	var loads atomic.Int32
	m := &model[int]{
		open:   func() (int, error) { loads.Add(1); return 1, nil },
		report: func(int, bool, error) {},
	}
	_, release, err := m.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, release, err := m.acquire(ctx)
		release()
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || loads.Load() != 1 {
			t.Fatalf("cancelled acquisition = %v, loads = %d", err, loads.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled acquisition waited for the active batch")
	}
}

func TestCancelledModelAcquisitionDoesNotLoadAnIdleModel(t *testing.T) {
	loads := 0
	m := &model[int]{
		open:   func() (int, error) { loads++; return 1, nil },
		report: func(int, bool, error) {},
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, release, err := m.acquire(ctx)
	release()
	if !errors.Is(err, context.Canceled) || loads != 0 {
		t.Fatalf("cancelled acquisition = %v, loads = %d", err, loads)
	}
}

func TestModelIsReleasedOnlyAfterItsBatchFinishes(t *testing.T) {
	var closes atomic.Int32
	m := &model[int]{
		open:   func() (int, error) { return 1, nil },
		close:  func(int) { closes.Add(1) },
		report: func(int, bool, error) {},
	}
	_, release, err := m.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { m.release(); close(done) }()
	if closes.Load() != 0 {
		t.Fatal("model released while its batch was active")
	}
	release()
	select {
	case <-done:
		if closes.Load() != 1 {
			t.Fatalf("closes = %d, want 1", closes.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("model release did not finish")
	}
}

func TestAnExpiredModelIsLoadedAfreshForTheNextBatch(t *testing.T) {
	loads, closed := 0, []int{}
	m := &model[int]{
		open:   func() (int, error) { loads++; return loads, nil },
		close:  func(v int) { closed = append(closed, v) },
		report: func(int, bool, error) {},
	}
	batch := func(during func()) int {
		t.Helper()
		v, release, err := m.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		during()
		return v
	}
	m.expire() // nothing loaded yet: the first load is already the new one
	if v := batch(func() {
		m.expire()
		if len(closed) != 0 {
			t.Error("the model closed under a running batch")
		}
	}); v != 1 {
		t.Fatalf("first batch ran on load %d", v)
	}
	if v := batch(func() {}); v != 2 || !slices.Equal(closed, []int{1}) {
		t.Fatalf("after expiring, the batch ran on load %d with %v closed; want 2 and [1]", v, closed)
	}
	if v := batch(func() {}); v != 2 {
		t.Fatalf("the model was loaded again (%d) though nothing changed", v)
	}
}
