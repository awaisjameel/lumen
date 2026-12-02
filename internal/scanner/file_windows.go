//go:build windows

package scanner

import (
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// isHiddenOrSystem reports whether Windows marks the file or folder hidden or
// as part of the system.
func isHiddenOrSystem(info fs.FileInfo) bool {
	if a, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return a.FileAttributes&(windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) != 0
	}
	return false
}

// spelled is path as the folders between root and it are named on disk now,
// root itself as given. A folder renamed only in case is reported under both
// its names, and either opens it. A part that cannot be looked up is kept.
func spelled(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	cur := root
	for name := range strings.SplitSeq(rel, string(filepath.Separator)) {
		next := filepath.Join(cur, name)
		if p, err := windows.UTF16PtrFromString(next); err == nil {
			var found windows.Win32finddata
			if h, err := windows.FindFirstFile(p, &found); err == nil {
				_ = windows.FindClose(h) // only looked up
				next = filepath.Join(cur, windows.UTF16ToString(found.FileName[:]))
			}
		}
		cur = next
	}
	return cur
}
