package fileops

import (
	"context"
	"errors"
	"sync"
)

// SpaceReserve admits work that writes to one drive at the same time. Each
// reservation must fit beside the bytes the others still hold, so concurrent
// work cannot together use the margin CopySpace keeps free. A reservation
// that does not fit waits for another to be given back; one that does not
// fit on its own fails with ErrCopySpace, as CopySpace would. The zero value
// is ready to use.
type SpaceReserve struct {
	// Check reports whether a folder's drive has room for bytes more, with
	// ErrCopySpace when it has not. Nil means CopySpace.
	Check func(ctx context.Context, folder string, bytes int64) error

	mu    sync.Mutex
	held  int64
	freed chan struct{} // closed when bytes are given back; nil while no one waits
}

// Reserve holds bytes in folder's drive until release is called.
func (s *SpaceReserve) Reserve(ctx context.Context, folder string, bytes int64) (release func(), err error) {
	check := s.Check
	if check == nil {
		check = CopySpace
	}
	for {
		s.mu.Lock()
		err := check(ctx, folder, s.held+bytes)
		if err == nil {
			s.held += bytes
			s.mu.Unlock()
			var once sync.Once
			return func() { once.Do(func() { s.giveBack(bytes) }) }, nil
		}
		if s.held == 0 || !errors.Is(err, ErrCopySpace) {
			s.mu.Unlock()
			return nil, err
		}
		if s.freed == nil {
			s.freed = make(chan struct{})
		}
		freed := s.freed
		s.mu.Unlock()
		select {
		case <-freed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *SpaceReserve) giveBack(bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held -= bytes
	if s.freed != nil {
		close(s.freed)
		s.freed = nil
	}
}
