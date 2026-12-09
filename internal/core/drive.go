package core

// DriveWorkers is how many files to read or write at once on drives that do
// not seek, within a CPU budget of threads. Eight readers improved cold NVMe
// scans and exports; higher counts varied under contention.
func DriveWorkers(threads int) int { return min(8, max(1, threads), MaxCPUThreads()) }
