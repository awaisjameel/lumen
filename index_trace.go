package main

import (
	"log/slog"
	"os"
	"runtime/trace"
)

// traceIndex records a local Go trace during an explicit scratch-library run.
func traceIndex(dir string) func() {
	if os.Getenv("LUMEN_INDEX_TRACE") != "1" || os.Getenv("LUMEN_DATA_DIR") == "" {
		return func() {}
	}
	f, err := os.CreateTemp(dir, "index-*.trace")
	if err != nil {
		slog.Warn("create index trace", "err", err)
		return func() {}
	}
	if err := trace.Start(f); err != nil {
		slog.Warn("start index trace", "err", err)
		_ = f.Close()
		return func() {}
	}
	slog.Info("index trace started", "path", f.Name())
	return func() {
		trace.Stop()
		if err := f.Close(); err != nil {
			slog.Warn("close index trace", "err", err)
		}
	}
}
