//go:build !windows

package core

// PhysicalMemory is 0 where Lumen does not read the PC's memory.
func PhysicalMemory() uint64 { return 0 }
