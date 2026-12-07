package fileops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"lumen/internal/core"
	"lumen/internal/scanner"
	"lumen/internal/store"
)

// ErrExists means a move found something at its destination and left it
// alone: moves never replace.
var ErrExists = errors.New("something is already at the destination")

// What a chosen move, rename or export is refused for before any file is
// touched. services gives each a code, so the UI explains it in its own words.
var (
	ErrInvalidFileName     = errors.New("the file name cannot be used")
	ErrDestinationOutside  = errors.New("the destination must keep the format and stay inside its source folder")
	ErrDestinationFolder   = errors.New("the destination crosses a link or is not a folder")
	ErrDestinationExcluded = errors.New("the destination is excluded from indexing")
	ErrDestinationBlocked  = errors.New("the destination is blocked")
	ErrSourceChanged       = errors.New("the source changed; preview again")
)

// Why a file is left out of a plan (as a skipped move) or skipped when a run
// reaches it. They are the Error of the move, and frontend/src/bridge
// mirrors them so that the UI can explain each in its own words; anything
// else in a move's Error is an operating system message.
const (
	ReasonMissing       = store.MoveRefusedMissing       // the file is not at its place on disk (or in the library)
	ReasonNotVisible    = store.MoveRefusedNotVisible    // blocked, trashed or hidden since the preview
	ReasonBlockedFolder = store.MoveRefusedBlockedFolder // the destination folder is blocked
	ReasonChanged       = "changed"                      // its size or time differ from the preview
	ReasonTaken         = "taken"                        // something appeared at the destination
	ReasonTooLong       = "too_long"                     // the new path would pass what Windows allows
	ReasonNotAFolder    = "not_a_folder"                 // a file, link or junction is in the way of a folder
	// ReasonSidecarTaken is on a move whose photo moved but whose sidecar
	// stayed, because something is at the sidecar's new name.
	ReasonSidecarTaken = "sidecar_taken"
	// The last two are an export's alone.
	ReasonUnsupported = "unsupported" // nothing here can render that format
	ReasonInterrupted = "interrupted" // Lumen stopped while the copy was being written
)

// SidecarExt follows a photo's whole file name to name its XMP sidecar
// (IMG_1.jpg.xmp), as Lumen's own export and other programs write it.
const SidecarExt = ".xmp"

// sidecarOf is the name of a photo's sidecar. The file system folds case, so
// a sidecar spelt ".XMP" is the one this name finds.
func sidecarOf(photo string) string { return photo + SidecarExt }

// Planned is a dry run: the moves a template would make.
type Planned struct {
	// Moves are the files that would move (planned) and those left out with a
	// reason (skipped), in the order of the snapshot. Files already where the
	// template puts them are not among them.
	Moves   []store.OrganiseMove
	InPlace int // files already where the template puts them
	Renamed int // moves whose name took a " (2)" for a collision
	// Sidecars is how many of the moves take an XMP sidecar along: one is
	// found beside the photo, and nothing is at its new name.
	Sidecars int
}

// Plan works out where template would put every file of the snapshot. Each
// file stays inside its own source. A destination is never a path anything
// else has: a file on disk, a file the library knows, another planned file,
// or a case-folded twin of one of them all push the name on to " (2)",
// " (3)"…; so nothing is overwritten. The disk is only read.
func Plan(ctx context.Context, template string, snap store.OrganiseSnapshot) (Planned, error) {
	tmpl, err := ParseTemplate(template)
	if err != nil {
		return Planned{}, err
	}
	p := newPlanner(snap)
	out := Planned{Moves: []store.OrganiseMove{}}
	for _, f := range snap.Files {
		if err := ctx.Err(); err != nil {
			return Planned{}, err
		}
		move, inPlace := p.plan(ctx, tmpl, f)
		switch {
		case inPlace:
			out.InPlace++
		case move.State == core.MovePlanned:
			out.Moves = append(out.Moves, move)
			if move.Renamed {
				out.Renamed++
			}
			if move.Sidecar == store.SidecarPlanned {
				out.Sidecars++
			}
		default:
			out.Moves = append(out.Moves, move)
		}
	}
	if err := ctx.Err(); err != nil {
		return Planned{}, err
	}
	return out, nil
}

// planner holds what planning one file needs to know about the others.
type planner struct {
	snap  store.OrganiseSnapshot
	names nameReservations
	dirs  map[string]dirState // folded folder -> what is at that path
}

func newPlanner(snap store.OrganiseSnapshot) *planner {
	return &planner{snap: snap, names: newNameReservations(), dirs: map[string]dirState{}}
}

func (p *planner) reserve(path string) {
	p.names.reserve(core.Fold(path))
	p.names.reserve(core.Fold(sidecarOf(path)))
}

type dirState int

const (
	dirFolder  dirState = iota // a real folder
	dirMissing                 // nothing there
	dirBlocked                 // a file, link or junction, or unreadable: nothing may go through it
)

// plan decides the destination of one file. inPlace reports a file that is
// already where the template puts it.
func (p *planner) plan(ctx context.Context, tmpl Template, f store.OrganiseFile) (move store.OrganiseMove, inPlace bool) {
	move = store.OrganiseMove{FileID: f.FileID, AssetID: f.AssetID, Root: f.Root, From: f.Path, State: core.MovePlanned}
	skip := func(reason string) (store.OrganiseMove, bool) {
		move.State, move.Error = core.MoveSkipped, reason
		return move, false
	}
	ext := filepath.Ext(f.Path)
	r := tmpl.Render(Values{
		Taken: time.Unix(f.TakenAt, 0).UTC(), Event: f.Event, Place: f.Place, Camera: f.Camera,
		Stem: strings.TrimSuffix(filepath.Base(f.Path), ext), Ext: ext,
	})
	dir := filepath.Join(append([]string{f.Root}, r.Dirs...)...)
	for _, blocked := range p.snap.BlockedDirs {
		if core.IsWithin(dir, blocked) {
			move.To = filepath.Join(dir, r.Stem+r.Ext)
			return skip(ReasonBlockedFolder)
		}
	}

	base := filepath.Join(dir, r.Stem+r.Ext)
	series := core.Fold(base)
	own := core.Fold(f.Path)
	start := p.names.first(series)
	// A file already at a suffix of this destination can stay in place,
	// even when an earlier row advanced past its name.
	if start > 1 && (own == series || strings.HasPrefix(own, core.Fold(filepath.Join(dir, r.Stem))+" (")) {
		start = 1
	}
	suffix := start
	for ; suffix <= maxCollisions; suffix++ {
		if ctx.Err() != nil {
			return move, false
		}
		candidate, key := base, series
		if suffix > 1 {
			candidate = filepath.Join(dir, r.Stem+collisionSuffix(suffix)+r.Ext)
			key = core.Fold(candidate)
		}
		if key == own {
			return move, true // it is already here (under the name a collision gave it, perhaps)
		}
		// A photo never lands beside a sidecar that is not its own, and its own
		// sidecar's new name must be free too: both names are checked.
		side := sidecarOf(candidate)
		if p.taken(key, candidate) || p.taken(core.Fold(side), side) {
			continue
		}
		move.To, move.Renamed = candidate, suffix > 1
		break
	}

	if suffix > maxCollisions {
		move.To = base
		return skip(ReasonTaken)
	}

	hasSidecar, _ := exists(sidecarOf(f.Path))
	longest := move.To
	if hasSidecar {
		longest = sidecarOf(move.To)
	}
	switch {
	case len(utf16.Encode([]rune(longest))) > maxPathLen:
		return skip(ReasonTooLong)
	case !p.folderUsable(f.Root, dir):
		return skip(ReasonNotAFolder)
	}
	// A name the scanner skips (a hidden or system folder that already
	// exists) would lose the file at the next full scan. The scanner's own
	// rule decides.
	if _, _, excluded := scanner.Exclusion(f.Root, move.To, nil); excluded {
		return skip(ReasonNotAFolder)
	}
	info, err := os.Lstat(f.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return skip(ReasonMissing)
	case err != nil:
		return skip(err.Error())
	case info.Size() != f.Size || info.ModTime().UnixNano() != f.MTime:
		// The library has not caught up with the file yet; it is not moved
		// on a guess about what is in it.
		return skip(ReasonChanged)
	}
	move.Size, move.MTime = info.Size(), info.ModTime().UnixNano()
	if hasSidecar {
		move.Sidecar = store.SidecarPlanned
	}
	p.reserve(move.To)
	p.names.advance(series, suffix)
	return move, false
}

// taken reports whether a name is not free: planned for another file, a
// file the library has, or anything on disk (a case-folded twin included: the
// file system folds as Windows does). A path that cannot be read counts as
// taken, to be safe.
func (p *planner) taken(key, path string) bool {
	if p.names.used[key] || p.snap.Known[key] {
		return true
	}
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// folderUsable reports whether dir, inside root, can be made or used: no
// folder on the way down is a file, a link or a junction, which would take a
// file out of its source or make a folder impossible.
func (p *planner) folderUsable(root, dir string) bool {
	var chain []string // dir and its parents, down to just below root
	for d := dir; core.Fold(d) != core.Fold(root) && core.IsWithin(d, root); d = filepath.Dir(d) {
		chain = append(chain, d)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		state := p.dirState(chain[i])
		if state == dirBlocked {
			return false
		}
		if state == dirMissing {
			return true // nothing below a folder that is not there can be in the way
		}
	}
	return true
}

func (p *planner) dirState(dir string) dirState {
	key := core.Fold(dir)
	if s, ok := p.dirs[key]; ok {
		return s
	}
	s := dirFolder
	switch info, err := os.Lstat(dir); {
	case errors.Is(err, fs.ErrNotExist):
		s = dirMissing
	case err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0:
		s = dirBlocked
	}
	p.dirs[key] = s
	return s
}

// describe is a move for log lines and errors: never the paths of photos,
// which may be blocked ones.
func describe(m store.OrganiseMove) string {
	return fmt.Sprintf("move %d of asset %d", m.Seq, m.AssetID)
}

// reasonOf is what a failure is called in a move's row, which the UI shows:
// Windows's own words for what went wrong, without the paths that
// *os.PathError and *os.LinkError add (the row says which file it is).
func reasonOf(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return linkErr.Err.Error()
	}
	return err.Error()
}

// kindOf is the type of an error, for a log line that must not carry a path.
func kindOf(err error) string { return fmt.Sprintf("%T", err) }

// errnoOf is the operating system's code for a failure, 0 if it has none.
func errnoOf(err error) int {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return int(errno)
	}
	return 0
}
