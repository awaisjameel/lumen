//go:build !windows

package media

import (
	"os"
	"time"
)

// On the unshipped targets use file identity, size and modification time.
func videoChangeTime(*os.File) (time.Time, bool) { return time.Time{}, true }
