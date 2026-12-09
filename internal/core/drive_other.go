//go:build !windows

package core

import (
	"context"
	"errors"
)

var errNoDrives = errors.New("drive queries are unavailable on this platform")

// Drive is where the volume holding path is mounted.
func Drive(string) (string, error) { return "", errNoDrives }

// SeekPenalty reports whether the drive holding path seeks between files.
func SeekPenalty(ctx context.Context, _ string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return false, errNoDrives
}
