//go:build windows

package media

import (
	"encoding/binary"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// FILE_BASIC_INFO contains four 64-bit times followed by the attributes.
// ChangeTime also detects writes that preserve the last-write timestamp.
func videoChangeTime(f *os.File) (time.Time, bool) {
	var info struct {
		_    [0]uint64 // The Windows query needs an eight-byte aligned buffer.
		data [40]byte
	}
	if err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileBasicInfo, &info.data[0], uint32(len(info.data))); err != nil {
		return time.Time{}, false
	}
	ticks := binary.LittleEndian.Uint64(info.data[24:32])
	if ticks == 0 {
		return time.Time{}, false
	}
	change := windows.Filetime{LowDateTime: uint32(ticks), HighDateTime: uint32(ticks >> 32)}
	return time.Unix(0, change.Nanoseconds()), true
}
