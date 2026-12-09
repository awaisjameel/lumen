//go:build windows

package core

import (
	"context"
	"encoding/binary"
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Drive is where the volume holding path is mounted, which may be a folder.
func Drive(path string) (string, error) {
	mount, err := driveMount(path)
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(mount), nil
}

func driveMount(path string) ([]uint16, error) {
	p, err := windows.UTF16FromString(path)
	if err != nil {
		return nil, err
	}
	// An absolute path's mount point is a prefix of it, with a separator
	// after; a relative path resolves first, to any length Windows allows.
	size := len(p) + 1
	if !filepath.IsAbs(path) {
		size = 32768
	}
	mount := make([]uint16, size)
	if err := windows.GetVolumePathName(&p[0], &mount[0], uint32(len(mount))); err != nil {
		return nil, err
	}
	return mount, nil
}

// SeekPenalty reports whether the volume holding path, including one mounted
// in a folder, seeks between files: a spinning disk. Remote volumes and
// drives that do not say are an error, for the caller's own default.
func SeekPenalty(ctx context.Context, path string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	mount, err := driveMount(path)
	if err != nil {
		return false, err
	}
	kind := windows.GetDriveType(&mount[0])
	if kind != windows.DRIVE_FIXED && kind != windows.DRIVE_REMOVABLE {
		return false, errors.New("drive type is unknown or remote")
	}
	var volume [50]uint16
	if err := windows.GetVolumeNameForVolumeMountPoint(&mount[0], &volume[0], uint32(len(volume))); err != nil {
		return false, err
	}
	device, err := windows.UTF16PtrFromString(strings.TrimSuffix(windows.UTF16ToString(volume[:]), `\`))
	if err != nil {
		return false, err
	}
	handle, err := windows.CreateFile(device, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// These byte buffers match STORAGE_PROPERTY_QUERY and DEVICE_SEEK_PENALTY_DESCRIPTOR.
	// A zero query type requests the standard descriptor; the property id is seven.
	var query, descriptor [12]byte
	binary.LittleEndian.PutUint32(query[:4], 7)
	var returned uint32
	const storageQueryProperty = 0x2d1400
	if err := windows.DeviceIoControl(handle, storageQueryProperty, &query[0], uint32(len(query)), &descriptor[0], uint32(len(descriptor)), &returned, nil); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return seekPenaltyDescriptor(descriptor[:], returned)
}

func seekPenaltyDescriptor(raw []byte, returned uint32) (bool, error) {
	if returned < 12 || len(raw) < 12 || binary.LittleEndian.Uint32(raw[:4]) < 12 || binary.LittleEndian.Uint32(raw[4:8]) < 12 || raw[8] > 1 {
		return false, errors.New("drive returned an invalid seek penalty descriptor")
	}
	return raw[8] != 0, nil
}
