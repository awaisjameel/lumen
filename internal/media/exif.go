package media

import (
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/bep/imagemeta"

	"lumen/internal/core"
)

var exifFormats = map[core.Family]imagemeta.ImageFormat{
	core.FamilyJPEG: imagemeta.JPEG, core.FamilyTIFF: imagemeta.TIFF, core.FamilyPNG: imagemeta.PNG,
	core.FamilyWebP: imagemeta.WebP, core.FamilyAVIF: imagemeta.AVIF, core.FamilyHEIF: imagemeta.HEIF,
}

type photoTags map[string]imagemeta.TagInfo

// readPhotoEXIF reads only what the index and inspector use, from the primary
// image. Thumbnails can have their own dimensions, dates and orientation.
func readPhotoEXIF(r io.ReadSeeker, format imagemeta.ImageFormat) photoTags {
	if format == imagemeta.ImageFormatAuto {
		return nil
	}
	fields := photoTags{}
	_, err := imagemeta.Decode(imagemeta.Options{
		R: r, ImageFormat: format, Sources: imagemeta.EXIF,
		ShouldHandleTag: func(t imagemeta.TagInfo) bool {
			if t.Namespace != "IFD0" && t.Namespace != "IFD0/ExifIFDP" && t.Namespace != "IFD0/GPSInfoIFD" {
				return false
			}
			switch t.Tag {
			case "DateTimeOriginal", "CreateDate", "ModifyDate", "Make", "Model", "Orientation",
				"ExifImageWidth", "ExifImageHeight", "ImageWidth", "ImageHeight",
				"GPSLatitude", "GPSLongitude", "GPSLatitudeRef", "GPSLongitudeRef",
				"LensModel", "ExposureTime", "FNumber", "ISO":
				return true
			}
			return false
		},
		HandleTag: func(t imagemeta.TagInfo) error {
			fields[t.Tag] = t
			return nil
		},
	})
	if err != nil {
		return nil // Optional tags from an incomplete directory are unreliable.
	}
	return fields
}

func (f photoTags) text(key string) string {
	s, _ := f[key].Value.(string)
	return strings.TrimSpace(strings.TrimRight(s, "\x00"))
}

func (f photoTags) number(key string) int {
	switch v := f[key].Value.(type) {
	case uint16:
		return int(v)
	case uint32:
		return int(v)
	}
	return 0
}

func (f photoTags) orientation() int {
	if o := f.number("Orientation"); o >= 1 && o <= 8 {
		return o
	}
	return 1
}

// Parse the camera's wall clock before choosing a date: constructing a time
// from unchecked fields would turn 30 February into a plausible day in March.
func (f photoTags) date(key string) time.Time {
	t, err := time.Parse("2006:01:02 15:04:05", f.text(key))
	if err != nil || !core.Plausible(t) {
		return time.Time{}
	}
	return t
}

func (f photoTags) metadata(m *Metadata) {
	if m.TakenAt = f.date("DateTimeOriginal"); m.TakenAt.IsZero() {
		m.TakenAt = f.date("CreateDate")
	}
	m.Modified = f.date("ModifyDate")
	m.RejectedModified = m.Modified.IsZero() && f.text("ModifyDate") != ""
	m.Camera = cameraName(f.text("Make"), f.text("Model"))
	m.Orientation = f.orientation()
	if m.Width == 0 || m.Height == 0 {
		m.Width, m.Height = f.number("ExifImageWidth"), f.number("ExifImageHeight")
		if m.Width == 0 || m.Height == 0 {
			m.Width, m.Height = f.number("ImageWidth"), f.number("ImageHeight")
		}
	}
	lat, latOK := f["GPSLatitude"].Value.(float64)
	lon, lonOK := f["GPSLongitude"].Value.(float64)
	if latOK && lonOK && validGPS(lat, lon) {
		if f.text("GPSLatitudeRef") == "S" {
			lat = -lat
		}
		if f.text("GPSLongitudeRef") == "W" {
			lon = -lon
		}
		m.Lat, m.Lon = &lat, &lon
	}
}

func (f photoTags) inspection(info *core.MediaInspection) {
	info.Orientation = f.orientation()
	info.Lens = f.text("LensModel")
	if r, ok := f["ExposureTime"].Value.(imagemeta.Rat[uint32]); ok && r.Den() != 0 && r.Num() != 0 {
		info.Exposure = strconv.FormatUint(uint64(r.Num()), 10) + "/" + strconv.FormatUint(uint64(r.Den()), 10)
	}
	if r, ok := f["FNumber"].Value.(imagemeta.Rat[uint32]); ok && r.Den() != 0 && r.Num() != 0 {
		info.Aperture = strconv.FormatFloat(r.Float64(), 'f', -1, 64)
	}
	if iso := f.number("ISO"); iso > 0 {
		info.ISO = strconv.Itoa(iso)
	}
}
