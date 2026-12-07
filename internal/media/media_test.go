package media

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bep/imagemeta"

	"lumen/internal/core"
)

// testdata/gopro.jpg is JPEG.jpg from github.com/evanoberholster/imagemeta
// (MIT): a real GoPro HERO4 photo with camera and capture tags.
func TestMetadataFindsTheGoProCameraAndCaptureDate(t *testing.T) {
	m, err := (Decoders{}).Metadata(t.Context(), "testdata/gopro.jpg", core.KindPhoto)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.TakenAt.Format(time.DateTime); got != "2016-10-11 16:59:50" {
		t.Errorf("date = %s, want 2016-10-11 16:59:50", got)
	}
	if m.Camera != "GoPro HERO4 Silver" {
		t.Errorf("camera = %q", m.Camera)
	}
	if m.Width != 1000 || m.Height != 563 {
		t.Errorf("size = %dx%d", m.Width, m.Height)
	}
}

func TestCancelledPhotoMetadataReturnsBeforeOpeningAFile(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, path := range []string{"gone.jpg", "gone.jxl", "gone.dng"} {
		if _, err := (Decoders{}).Metadata(ctx, path, core.KindPhoto); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: got %v, want cancellation", path, err)
		}
	}
}

// calendar.jpg is a generated 12x8 JPEG with an impossible original and
// modification date, a valid leap-day digitisation date and orientation 6.
func TestPhotoDatesRejectImpossibleDaysAndKeepOtherEXIF(t *testing.T) {
	m, err := (Decoders{}).Metadata(t.Context(), "testdata/calendar.jpg", core.KindPhoto)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.TakenAt.Format(time.DateTime); got != "2024-02-29 23:59:59" || !m.Modified.IsZero() {
		t.Errorf("taken %s, modified %v", got, m.Modified)
	}
	if m.Camera != "Lumen Date fixture" || m.Width != 8 || m.Height != 12 || m.Orientation != 6 {
		t.Errorf("other metadata changed: %+v", m)
	}
}

func TestInspectorReadsCameraSettingsFromPNG(t *testing.T) {
	info, err := (Decoders{}).Inspect(t.Context(), "testdata/calendar.png", core.KindPhoto)
	if err != nil {
		t.Fatal(err)
	}
	if info.Orientation != 6 || info.Lens != "Fixture lens" || info.Exposure != "1/60" || info.Aperture != "2.8" || info.ISO != "200" {
		t.Fatalf("PNG inspection: %+v", info)
	}
}

func TestEXIFDatesReadTheFixedWidthDateAndRejectImpossibleDays(t *testing.T) {
	for value, want := range map[string]string{
		"2024:02:29 23:59:59":         "2024-02-29 23:59:59",
		"2024:02:29 23:59:59.120":     "2024-02-29 23:59:59",
		"2024:02:29 23:59:59+01:00":   "2024-02-29 23:59:59",
		"2023:02:29 10:00:00":         "",
		"2024:02:30 10:00:00":         "",
		"2024:02:29":                  "",
		"0000:00:00 00:00:00":         "",
		"    :  :     :  :  ":         "",
		"2024-02-29 23:59:59 garbage": "",
	} {
		got := photoTags{"DateTimeOriginal": {Value: value}}.date("DateTimeOriginal")
		if text := got.Format(time.DateTime); (want == "" && !got.IsZero()) || (want != "" && text != want) {
			t.Errorf("%q read as %v, want %q", value, got, want)
		}
	}
}

func TestInspectorWritesPhotoSettingsAsForCameraRAW(t *testing.T) {
	exposure, err := imagemeta.NewRat[uint32](10, 16)
	if err != nil {
		t.Fatal(err)
	}
	aperture, err := imagemeta.NewRat[uint32](71, 10)
	if err != nil {
		t.Fatal(err)
	}
	var info core.MediaInspection
	photoTags{
		"ExposureTime": {Value: exposure},
		"FNumber":      {Value: aperture},
		"ISO":          {Value: []any{uint16(400), uint16(0)}},
	}.inspection(&info)
	if info.Exposure != exposureTime(0.625) || info.Aperture != "7.1" || info.ISO != "400" {
		t.Fatalf("settings: %+v", info)
	}
}
