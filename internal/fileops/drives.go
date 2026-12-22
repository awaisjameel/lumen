package fileops

import (
	"context"
	"log/slog"

	"lumen/internal/core"
)

// Drives asks each drive a batch reads or writes, once, whether it seeks
// between files. Batches that touch only drives that do not seek work on
// several files at once (core.DriveWorkers); a spinning disk, or a drive that
// cannot say, takes one file at a time. The zero value is ready to use.
type Drives struct {
	// SeekPenalty is the probe, core.SeekPenalty when nil.
	SeekPenalty func(context.Context, string) (bool, error)

	mount   func(string) (string, error) // names a folder's drive: core.Drive, unless a test sets it
	folders map[string]bool              // whether each folded folder is on a quick drive
	quick   map[string]bool              // whether each folded drive was found not to seek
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
	if quick, asked := d.folders[key]; asked {
		return quick, nil
	}
	if d.folders == nil {
		d.folders, d.quick = map[string]bool{}, map[string]bool{}
	}
	mount := d.mount
	if mount == nil {
		mount = core.Drive
	}
	drive, err := mount(folder)
	quick := false
	if err != nil {
		slog.Debug("file batch: one file at a time", "err", err)
	} else if quick, err = d.quickDrive(ctx, drive); err != nil {
		return false, err
	}
	d.folders[key] = quick
	return quick, ctx.Err()
}

func (d *Drives) quickDrive(ctx context.Context, drive string) (bool, error) {
	key := core.Fold(drive)
	if quick, asked := d.quick[key]; asked {
		return quick, nil
	}
	probe := d.SeekPenalty
	if probe == nil {
		probe = core.SeekPenalty
	}
	seeks, err := probe(ctx, drive)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil || seeks {
		slog.Debug("file batch: one file at a time", "seeks", seeks, "err", err)
	}
	d.quick[key] = err == nil && !seeks
	return d.quick[key], nil
}
