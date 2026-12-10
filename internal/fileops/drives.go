package fileops

import (
	"context"
	"log/slog"

	"lumen/internal/core"
)

// Drives asks each drive a batch reads or writes, once, whether it seeks
// between files. Batches that touch only drives that do not seek work on
// several files at once (core.DriveWorkers); a spinning disk, or a drive that
// cannot say, keeps them to one file at a time. The zero value is ready to
// use.
type Drives struct {
	// SeekPenalty is the probe, core.SeekPenalty when nil.
	SeekPenalty func(context.Context, string) (bool, error)

	folders map[string]bool // folded folders already found on a quick drive
	quick   map[string]bool // folded drives found not to seek
}

// Quick reports whether every folder is on a drive found not to seek. Only
// an ended ctx is an error: a drive that cannot say is taken to seek.
func (d *Drives) Quick(ctx context.Context, folders ...string) (bool, error) {
	for _, folder := range folders {
		if quick, err := d.quickFolder(ctx, folder); err != nil || !quick {
			return false, err
		}
	}
	return true, nil
}

func (d *Drives) quickFolder(ctx context.Context, folder string) (bool, error) {
	key := core.Fold(folder)
	if d.folders[key] {
		return true, nil
	}
	probe := d.SeekPenalty
	if probe == nil {
		probe = core.SeekPenalty
	}
	drive, err := core.Drive(folder)
	seeks := false
	if err == nil && !d.quick[core.Fold(drive)] {
		seeks, err = probe(ctx, drive)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil || seeks {
		slog.Debug("file batch: one file at a time", "seeks", seeks, "err", err)
		return false, nil
	}
	if d.folders == nil {
		d.folders, d.quick = map[string]bool{}, map[string]bool{}
	}
	d.folders[key], d.quick[core.Fold(drive)] = true, true
	return true, nil
}
