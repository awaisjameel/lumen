package fileops

import "strconv"

// maxCollisions is how many same-named files one folder takes before the
// planner gives up on a name: far more than a folder of photos holds.
const maxCollisions = 9999

// collisionSuffix is what a name takes when n-1 others have it: " (2)".
func collisionSuffix(n int) string {
	if n <= 1 {
		return ""
	}
	return " (" + strconv.Itoa(n) + ")"
}

// nameReservations are shared by previews that give repeated names a
// suffix. Checks against the library and the disk belong to each planner.
type nameReservations struct {
	used map[string]bool
	next map[string]int
}

func newNameReservations() nameReservations {
	return nameReservations{used: map[string]bool{}, next: map[string]int{}}
}

func (r nameReservations) reserve(key string) bool {
	if r.used[key] {
		return false
	}
	r.used[key] = true
	return true
}

func (r nameReservations) first(key string) int {
	return max(r.next[key], 1)
}

// advance remembers the occupied prefix of this name's suffix sequence.
// Ordinary names need only their reservation. For repeated names, the
// prefix saves rechecking both reservations and occupied paths on disk.
func (r nameReservations) advance(key string, suffix int) {
	if suffix > 1 && suffix >= r.next[key] {
		r.next[key] = suffix + 1
	}
}
