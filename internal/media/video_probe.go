package media

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"lumen/internal/core"
)

// Even unusually chatty probes keep at most 128 small results, with no
// decoded frames, file handles or raw FFprobe output retained.
const (
	videoProbeEntries = 128
	videoProbeBytes   = 32 << 10

	// Windows can put immediate writes in the same clock tick. Do not
	// retain a result whose revision was still that recent at admission.
	videoProbeQuiet = 100 * time.Millisecond
)

type videoProbe struct {
	video      videoInfo
	videoErr   error // Inspection also works on files without a picture.
	inspection core.MediaInspection
	bytes      int // Raw output size bounds admission to the cache.
}

func (p videoProbe) supportsTrack(index int, kind core.TrackKind) bool {
	for _, t := range p.inspection.Tracks {
		if t.Index == index && t.Kind == kind {
			return t.Supported
		}
	}
	return false
}

// WithVideoProbeCache lets copies of d reuse probes for the same file
// revision. The app shares those copies across indexing and the viewer.
func (d Decoders) WithVideoProbeCache() Decoders {
	d.probes = &videoProbeCache{
		executable: d.FFprobe,
		entries:    make(map[string]videoProbeEntry),
		pending:    make(map[string]chan struct{}),
	}
	return d
}

type videoProbeCache struct {
	executable string
	mu         sync.Mutex // guards entries, pending and clock
	entries    map[string]videoProbeEntry
	pending    map[string]chan struct{}
	clock      uint64
}

type videoProbeEntry struct {
	source videoSource
	probe  videoProbe
	used   uint64
}

type videoSource struct {
	info   os.FileInfo
	change time.Time
}

func (s videoSource) same(other videoSource) bool {
	return s.change.Equal(other.change) && s.info.Size() == other.info.Size() &&
		s.info.ModTime().Equal(other.info.ModTime()) && os.SameFile(s.info, other.info)
}

// videoSourceAt gets the identity from the open handle. A later lookup of
// the path could report the identity of a replacement instead.
func videoSourceAt(ctx context.Context, path string) (videoSource, bool, error) {
	if err := ctx.Err(); err != nil {
		return videoSource{}, false, err
	}
	f, err := core.OpenShared(path)
	if err != nil {
		return videoSource{}, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return videoSource{}, false, err
	}
	if !info.Mode().IsRegular() {
		return videoSource{}, false, ErrUnsupported
	}
	change, ok := videoChangeTime(f)
	return videoSource{info: info, change: change}, ok, nil
}

func (c *videoProbeCache) read(ctx context.Context, path string,
	load func(context.Context, string) (videoProbe, error)) (videoProbe, error) {
	for {
		source, cacheable, err := videoSourceAt(ctx, path)
		if err != nil {
			return videoProbe{}, err
		}
		if !cacheable {
			// Some Windows filesystems cannot report a change time.
			return load(ctx, path)
		}
		c.mu.Lock()
		if e, ok := c.entries[path]; ok && e.source.same(source) {
			c.clock++
			e.used = c.clock
			c.entries[path] = e
			c.mu.Unlock()
			return e.probe, ctx.Err()
		}
		wait := c.pending[path]
		if wait == nil {
			wait = make(chan struct{})
			c.pending[path] = wait
			c.mu.Unlock()
			settled := time.Since(source.change) >= videoProbeQuiet
			p, err := load(ctx, path)
			if err == nil {
				after, stamped, statErr := videoSourceAt(ctx, path)
				err = statErr
				if err == nil && (!stamped || !source.same(after)) {
					err = errors.New("source changed during video probe")
				}
			}
			c.finish(path, source, p, settled && err == nil)
			return p, err
		}
		c.mu.Unlock()
		select {
		case <-wait:
			// A cancelled owner leaves the live callers to take a new turn.
		case <-ctx.Done():
			return videoProbe{}, ctx.Err()
		}
	}
}

func (c *videoProbeCache) finish(path string, source videoSource, p videoProbe, stable bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.pending[path])
	delete(c.pending, path)
	delete(c.entries, path)
	if stable && p.bytes <= videoProbeBytes {
		if len(c.entries) == videoProbeEntries {
			var oldest string
			used := c.clock
			for key, e := range c.entries {
				if e.used <= used {
					oldest, used = key, e.used
				}
			}
			delete(c.entries, oldest)
		}
		c.clock++
		c.entries[path] = videoProbeEntry{source: source, probe: p, used: c.clock}
	}
}
