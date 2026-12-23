package people

import (
	"context"
	"log/slog"
	"time"

	"lumen/internal/ai"
	"lumen/internal/store"
)

const (
	// quiet is how long new faces must stop arriving before clustering runs,
	// and maxWait how long it waits at most while they keep coming, so people
	// appear while a large library is still being indexed.
	quiet   = 3 * time.Second
	maxWait = 30 * time.Second
	// editQuiet is the same after the user corrected someone: they are looking
	// at the page, so only a run of quick corrections is waited out.
	editQuiet = 400 * time.Millisecond
	// stateIdle is how long after a run the kept faces and sums are held. They
	// make the next run cheap while faces keep arriving, and are about 100 MB
	// for 120,000 faces, so a library at rest gives them back; the run after
	// that loads everything once, as the first run does.
	stateIdle = 2 * time.Minute
)

// Engine keeps the people in step with the faces: whenever faces are saved
// or the user corrects someone, it clusters again once things go quiet.
type Engine struct {
	store  *store.Store
	model  ai.FaceModel
	params Params
	links  *Linker       // used only by Run's goroutine
	state  *clusterState // Only Run's goroutine uses this state.
	idle   time.Duration // stateIdle unless a test sets it
	nudge  chan struct{} // faces were saved
	edit   chan struct{} // the user corrected someone, or changed who counts as a person
}

// NewEngine prepares an engine for faces made by model. Call Run to start it.
func NewEngine(st *store.Store, m ai.FaceModel) *Engine {
	return &Engine{store: st, model: m, params: DefaultParams, links: NewLinker(DefaultParams), idle: stateIdle, nudge: make(chan struct{}, 1), edit: make(chan struct{}, 1)}
}

// Model is the face models the engine's faces come from.
func (e *Engine) Model() ai.FaceModel { return e.model }

// Nudge asks for clustering once faces stop arriving: some were saved.
func (e *Engine) Nudge() { signal(e.nudge) }

// Edited asks for clustering at once: the user corrected someone, or changed
// what makes a person.
func (e *Engine) Edited() { signal(e.edit) }

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default: // already asked
	}
}

// Run clusters once at start and then whenever nudged, until ctx ends.
// changed is called after a run that changed who is who.
func (e *Engine) Run(ctx context.Context, changed func()) {
	e.Nudge()
	var rest <-chan time.Time // fires once the kept state has gone unused for e.idle
	for {
		select {
		case <-ctx.Done():
			return
		case <-rest:
			e.release()
			rest = nil
			continue
		case <-e.nudge:
			if !e.settle(ctx, quiet) {
				return
			}
		case <-e.edit:
			if !e.settle(ctx, editQuiet) {
				return
			}
		}
		did, err := e.recluster(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			slog.Error("group faces", "err", err)
		case did:
			changed()
		}
		rest = time.After(e.idle)
	}
}

// settle waits until nothing has asked for clustering for a while, but not
// for ever; a correction shortens the wait, and faces that keep arriving do
// not lengthen it again. It reports false when ctx ended.
func (e *Engine) settle(ctx context.Context, wait time.Duration) bool {
	deadline, due := time.NewTimer(maxWait), time.NewTimer(wait)
	defer deadline.Stop()
	defer due.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-e.nudge:
			if wait == quiet {
				due.Reset(wait)
			}
		case <-e.edit:
			wait = editQuiet
			due.Reset(wait)
		case <-due.C:
			return true
		case <-deadline.C:
			return true
		}
	}
}

// release forgets the kept faces and sums; the linker keeps its links, so the
// next run is the full load the engine makes after starting.
func (e *Engine) release() { e.state = nil }

// recluster places the faces no one has placed yet, finds new people and
// merges people found twice. It reports whether anything changed.
func (e *Engine) recluster(ctx context.Context) (bool, error) {
	t := time.Now()
	grouping, err := e.store.FaceGrouping(ctx)
	if err != nil {
		return false, err
	}
	// A stricter choice first lets go of the people it no longer vouches for.
	dissolved, err := e.store.DissolveAutoPeople(ctx, grouping)
	if err != nil {
		return false, err
	}
	c, count, err := e.decide(ctx)
	if err != nil {
		return dissolved, err
	}
	if len(c.Assign) == 0 && len(c.NewPeople) == 0 && len(c.Merges) == 0 {
		return dissolved, nil
	}
	if err := e.store.ApplyClusters(ctx, c); err != nil {
		return dissolved, err
	}
	slog.Info("faces grouped", "faces", count, "placed", len(c.Assign), "new people", len(c.NewPeople),
		"merged", len(c.Merges), "took", time.Since(t).Round(time.Millisecond))
	return true, nil
}

// decide retains the input snapshot, not the proposed changes. A concurrent
// user correction or a refused merge is therefore picked up by the next read.
func (e *Engine) decide(ctx context.Context) (store.ClusterChanges, int, error) {
	grouping, err := e.store.FaceGrouping(ctx)
	if err != nil {
		return store.ClusterChanges{}, 0, err
	}
	if p := ParamsFor(grouping); p != e.params {
		if p.Threshold != e.params.Threshold {
			// The kept links and pairs are those that reached the old one.
			e.links, e.state = NewLinker(p), nil
		}
		e.params = p
	}
	if e.state == nil {
		e.state = newClusterState(e.params)
	}
	e.state.params = e.params // no kept sum depends on what can still differ here
	snapshot, err := e.store.ClusterSince(ctx, e.model.Version, e.state.cursor)
	if err != nil {
		return store.ClusterChanges{}, 0, err
	}
	if err := e.state.update(ctx, snapshot); err != nil {
		e.state = nil
		return store.ClusterChanges{}, 0, err
	}
	loose := e.state.looseFaces()
	var links map[int64][]int64
	if snapshot.Full {
		links, err = e.links.Update(ctx, snapshot.Faces)
	} else {
		links, err = e.links.updateChanged(ctx, loose, snapshot.Faces, snapshot.Removed)
	}
	if err != nil {
		// A retry must offer every changed fingerprint to the linker again.
		e.state = nil
		return store.ClusterChanges{}, 0, err
	}
	c, err := e.state.cluster(ctx, loose, snapshot.People, links)
	return c, len(e.state.faces), err
}
