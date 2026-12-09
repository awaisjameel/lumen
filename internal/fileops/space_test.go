package fileops

import (
	"context"
	"errors"
	"testing"
	"time"
)

// roomFor is a drive with room for limit bytes.
func roomFor(limit int64) func(context.Context, string, int64) error {
	return func(ctx context.Context, _ string, bytes int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if bytes > limit {
			return ErrCopySpace
		}
		return nil
	}
}

func TestASpaceReservationWaitsForAnotherBeforeItFits(t *testing.T) {
	s := SpaceReserve{Check: roomFor(100)}
	first, err := s.Reserve(t.Context(), "drive", 60)
	if err != nil {
		t.Fatal(err)
	}
	admitted := make(chan error, 1)
	go func() {
		release, err := s.Reserve(t.Context(), "drive", 60)
		if err == nil {
			release()
		}
		admitted <- err
	}()
	select {
	case err := <-admitted:
		t.Fatalf("both reservations were admitted together: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	first()
	first() // giving back twice returns the bytes once
	select {
	case err := <-admitted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting reservation was not admitted after the other was given back")
	}
	if s.held != 0 {
		t.Fatalf("%d bytes still held", s.held)
	}
}

func TestASpaceReservationThatCannotFitOnItsOwnFails(t *testing.T) {
	s := SpaceReserve{Check: roomFor(100)}
	if _, err := s.Reserve(t.Context(), "drive", 101); !errors.Is(err, ErrCopySpace) {
		t.Fatalf("%v, want ErrCopySpace", err)
	}
	if _, err := s.Reserve(t.Context(), "drive", 100); err != nil {
		t.Fatalf("the failed reservation kept its bytes: %v", err)
	}
}

func TestAWaitingSpaceReservationEndsWithItsContext(t *testing.T) {
	s := SpaceReserve{Check: roomFor(100)}
	if _, err := s.Reserve(t.Context(), "drive", 60); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Reserve(ctx, "drive", 60); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%v, want the context's deadline", err)
	}
	if s.held != 60 {
		t.Fatalf("%d bytes held, want only the first reservation's", s.held)
	}
}
