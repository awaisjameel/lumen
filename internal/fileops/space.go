package fileops

import (
	"context"
	"errors"
	"sync"

	"lumen/internal/core"
)

// SpaceReserve admits work that writes to drives at the same time. Each
// reservation must fit beside the bytes the others still hold on its drive,
// so concurrent work cannot together use the margin CopySpace keeps free. A
// reservation that does not fit waits for another on its drive to be given
// back; one that does not fit on its own fails with ErrCopySpace, as
// CopySpace would. The zero value is ready to use.
type SpaceReserve struct {
	// Check reports whether a folder's drive has room for bytes more, with
	// ErrCopySpace when it has not. Nil means CopySpace.
	Check func(ctx context.Context, folder string, bytes int64) error

	mu    sync.Mutex
	held  map[string]int64 // bytes held, by folded drive
	freed chan struct{}    // closed when bytes are given back; nil while no one waits
}

// Reserve holds bytes in folder's drive until release is called.
func (s *SpaceReserve) Reserve(ctx context.Context, folder string, bytes int64) (release func(), err error) {
	check := s.Check
	if check == nil {
		check = CopySpace
	}
	drive := spaceDrive(folder)
	for {
		s.mu.Lock()
		held := s.held[drive]
		err := check(ctx, folder, held+bytes)
		if err == nil {
			if s.held == nil {
				s.held = map[string]int64{}
			}
			s.held[drive] += bytes
			s.mu.Unlock()
			var once sync.Once
			return func() { once.Do(func() { s.giveBack(drive, bytes) }) }, nil
		}
		if held == 0 || !errors.Is(err, ErrCopySpace) {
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

func (s *SpaceReserve) giveBack(drive string, bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held[drive] -= bytes; s.held[drive] == 0 {
		delete(s.held, drive)
	}
	if s.freed != nil {
		close(s.freed)
		s.freed = nil
	}
}

// spaceDrive is the folded drive whose free space folder uses, or the folder
// itself where Windows cannot say.
func spaceDrive(folder string) string {
	if drive, err := core.Drive(folder); err == nil {
		return core.Fold(drive)
	}
	return core.Fold(folder)
}
