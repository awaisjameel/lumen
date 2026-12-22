package scanner

import (
	"context"
	"log/slog"

	"lumen/internal/core"
)

// hashWorkers keeps explicit overrides for callers measuring scan throughput.
// Unknown drives keep the four-reader ceiling within the user's budget.
func (s *Scanner) hashWorkers(ctx context.Context, root string) int {
	if s.HashWorkers > 0 {
		return s.HashWorkers
	}
	probe := s.seekPenalty
	if probe == nil {
		probe = core.SeekPenalty
	}
	seeks, probeErr := probe(ctx, root)
	if probeErr != nil {
		if ctx.Err() == nil {
			slog.Debug("query drive seek penalty", "path", root, "err", probeErr)
		}
	} else if seeks {
		return 1
	}
	threads := core.DefaultCPUThreads()
	if s.Store != nil {
		n, err := s.Store.CPUThreads(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Debug("read fingerprint thread budget", "err", err)
			}
			return 1
		}
		threads = n
	}
	workers := core.DriveWorkers(threads)
	if probeErr != nil {
		return min(4, workers)
	}
	return workers
}
