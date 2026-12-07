// Package media reads what is inside media files: metadata, pixels and
// thumbnails. It never writes to a user's original files.
package media

import (
	"context"
	"image"
	"io"
	"math"
	"strings"
	"time"

	"lumen/internal/core"
	"lumen/internal/media/vips"
)

// Metadata is what the metadata stage extracts from one file.
type Metadata struct {
	TakenAt          time.Time // zero if the file has no capture date
	RejectedModified bool      // an invalid EXIF save time may already be stored as a file-time guess
	Modified         time.Time // when its EXIF says it was last saved (not a capture date); zero if unknown
	Width            int       // as displayed, i.e. after orientation
	Height           int
	Orientation      int // EXIF 1..8
	Camera           string
	Lat, Lon         *float64
	Duration         int64  // a video's length, ms
	VideoCodec       string // a video's codecs, as FFmpeg names them
	AudioCodec       string // "" = silent
}

// Metadata reads capture date, size, orientation, camera and GPS from photos
// and container tags and stream details from videos.
func (d Decoders) Metadata(ctx context.Context, path string, kind core.Kind) (Metadata, error) {
	if kind == core.KindVideo {
		v, err := d.probe(ctx, path)
		if err != nil {
			return Metadata{Orientation: 1}, err
		}
		m := Metadata{
			TakenAt: v.Capture.takenAt(time.Now()), Width: v.Width, Height: v.Height, Orientation: 1, Camera: v.Camera,
			Duration: v.Duration, VideoCodec: v.Codec, AudioCodec: v.Audio,
		}
		if v.HasLocation {
			m.Lat, m.Lon = &v.Lat, &v.Lon
		}
		return m, nil
	}

	m := Metadata{Orientation: 1}
	f, family, err := openPhoto(ctx, path)
	if f != nil {
		defer f.Close()
	}
	switch family {
	case core.FamilyRAW:
		return d.rawMetadata(ctx, path)
	case core.FamilyJXL:
		return d.jxlMetadata(ctx, path)
	default: // The common readers use the open handle below.
	}
	if kind != core.KindPhoto {
		return m, nil
	}
	if err != nil {
		return m, err
	}

	// The pixel size from the image itself: EXIF's can be the size before
	// an editor cropped it. Go reads the common formats' headers.
	if cfg, _, err := image.DecodeConfig(f); err == nil {
		m.Width, m.Height = cfg.Width, cfg.Height
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return m, err
	}

	readPhotoEXIF(f, exifFormats[family]).metadata(&m)

	// Neither Go nor the EXIF knows the size: libvips reads the header of
	// the rest (AVIF, HEIC).
	if m.Width == 0 || m.Height == 0 {
		if w, h, err := vips.Size(path); err == nil {
			m.Width, m.Height = w, h
		}
	}
	if m.Orientation >= 5 { // 5..8 are rotated a quarter turn
		m.Width, m.Height = m.Height, m.Width
	}
	return m, nil
}

func validGPS(lat, lon float64) bool {
	if math.IsNaN(lat) || math.IsNaN(lon) || (lat == 0 && lon == 0) {
		return false
	}
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}

// cameraName joins make and model without repeating the make ("Canon Canon EOS R6").
func cameraName(maker, model string) string {
	switch {
	case model == "":
		return maker
	case maker == "" || strings.HasPrefix(strings.ToLower(model), strings.ToLower(maker)):
		return model
	}
	return maker + " " + model
}
