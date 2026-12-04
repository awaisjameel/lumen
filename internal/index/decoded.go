package index

import (
	"sync"
	"time"

	"lumen/internal/media"
)

// The thumbnail stage keeps up to decodedMax photos it decoded at faceSide
// (about 9 MB each) for the faces stage, which would otherwise decode each
// photo again: a third of a photo's decoding work. Photos the faces stage
// hasn't taken within decodedTTL are dropped.
const (
	decodedMax = 16
	decodedTTL = 2 * time.Minute
)

// decoded holds those photos, by asset.
type decoded struct {
	mu     sync.Mutex
	photos map[int64]*decodedPhoto
}

type decodedPhoto struct {
	im          media.Image
	orientation int       // the orientation it was turned upright by
	at          time.Time // zero until the thumbnail has been written
}

// expire drops photos kept too long. Call with mu held.
func (d *decoded) expire() {
	for id, p := range d.photos {
		if !p.at.IsZero() && time.Since(p.at) > decodedTTL {
			delete(d.photos, id)
		}
	}
}

// reserve claims a slot before the thumbnail stage decodes a larger image.
// Finish with that image once the thumbnail has been written, or with an
// empty image on failure. Clearing or consuming the slot retires the claim.
func (d *decoded) reserve(id int64, orientation int) func(media.Image) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	if d.photos[id] != nil || len(d.photos) == decodedMax {
		return nil
	}
	if d.photos == nil {
		d.photos = make(map[int64]*decodedPhoto, decodedMax)
	}
	p := &decodedPhoto{orientation: orientation}
	d.photos[id] = p
	return func(im media.Image) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.photos[id] != p {
			return
		}
		if im.Pix == nil {
			delete(d.photos, id)
			return
		}
		p.im, p.at = im, time.Now()
	}
}

// take removes and returns asset id's photo, if it is kept and was turned
// upright by orientation.
func (d *decoded) take(id int64, orientation int) (media.Image, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.photos[id]
	delete(d.photos, id)
	if p == nil || p.at.IsZero() || p.orientation != orientation || time.Since(p.at) > decodedTTL {
		return media.Image{}, false
	}
	return p.im, true
}

// ids lists the kept photos.
func (d *decoded) ids() []int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	ids := make([]int64, 0, len(d.photos))
	for id, p := range d.photos {
		if !p.at.IsZero() {
			ids = append(ids, id)
		}
	}
	return ids
}

// clear drops every photo (the faces stage stopped).
func (d *decoded) clear() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.photos)
}
