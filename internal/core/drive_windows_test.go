//go:build windows

package core

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSeekPenaltyRequiresACompleteDescriptor(t *testing.T) {
	raw := make([]byte, 12)
	binary.LittleEndian.PutUint32(raw[:4], 12)
	binary.LittleEndian.PutUint32(raw[4:8], 12)
	for _, seeks := range []byte{0, 1} {
		raw[8] = seeks
		got, err := seekPenaltyDescriptor(raw, 12)
		if err != nil || got != (seeks == 1) {
			t.Fatalf("descriptor=%d: %v, %v", seeks, got, err)
		}
	}
	for _, tc := range []struct {
		name     string
		raw      []byte
		returned uint32
	}{
		{"short return", raw, 8}, {"short buffer", raw[:8], 12}, {"invalid header", make([]byte, 12), 12},
		{"invalid boolean", append(append([]byte{}, raw[:8]...), 2, 0, 0, 0), 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := seekPenaltyDescriptor(tc.raw, tc.returned); err == nil {
				t.Fatal("invalid drive response accepted")
			}
		})
	}
}

func TestDriveProbeReportsCancellationBeforeOpeningTheVolume(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := SeekPenalty(ctx, `Z:\missing`); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled probe=%v", err)
	}
}

func TestDriveNamesTheVolumeHoldingAPath(t *testing.T) {
	dir := t.TempDir()
	drive, err := Drive(filepath.Join(dir, "not yet written.jpg"))
	if err != nil || !IsWithin(dir, drive) {
		t.Fatalf("drive of %s = %q, %v", dir, drive, err)
	}
	for _, path := range []string{dir, filepath.VolumeName(dir) + `\`} {
		if again, err := Drive(path); err != nil || again != drive {
			t.Fatalf("%s on the same volume named %q, %v", path, again, err)
		}
	}
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want, err := Drive(working)
	if got, gotErr := Drive("relative"); err != nil || gotErr != nil || got != want {
		t.Fatalf("a relative path named %q, %v; its folder's drive is %q, %v", got, gotErr, want, err)
	}
}

func BenchmarkDriveSeekPenalty(b *testing.B) {
	root := os.Getenv("LUMEN_SCAN_BENCH_ROOT")
	if root == "" {
		b.Fatal("LUMEN_SCAN_BENCH_ROOT must name a folder on the drive to probe")
	}
	for range b.N {
		seeks, err := SeekPenalty(b.Context(), root)
		if err != nil {
			b.Fatal(err)
		}
		b.Logf("seek_penalty=%v", seeks)
	}
}
