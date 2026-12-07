package media

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/bmp"

	"lumen/internal/core"
	"lumen/internal/testenv"
)

func TestContentFamilyBelievesTheBytesOverTheName(t *testing.T) {
	ftyp := func(brands ...string) []byte {
		b := []byte{0, 0, 0, byte(8 + 4*len(brands)), 'f', 't', 'y', 'p'}
		for _, brand := range brands {
			b = append(b, brand...)
		}
		return append(b, make([]byte, 64)...)
	}
	const version = "\x00\x00\x00\x00"
	for _, c := range []struct {
		name string
		head []byte
		want core.Family
	}{
		{"a.png", []byte("\xff\xd8\xff\xe0"), core.FamilyJPEG},
		{"a.jpg", []byte("\x89PNG\r\n\x1a\n"), core.FamilyPNG},
		{"a.jpg", []byte("GIF89a"), core.FamilyGIF},
		{"a.jpg", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), core.FamilyWebP},
		{"a.jpg", []byte("RIFF\x00\x00\x00\x00AVI LIST"), core.FamilyJPEG}, // not a photo: as named
		{"a.jpg", []byte("II*\x00\x08\x00\x00\x00"), core.FamilyTIFF},
		{"a.jpg", []byte("MM\x00*\x00\x00\x00\x08"), core.FamilyTIFF},
		{"a.jpg", []byte("\xff\x0a\x00"), core.FamilyJXL},
		{"a.jpg", []byte("\x00\x00\x00\x0cJXL \x0d\x0a\x87\x0a"), core.FamilyJXL},
		{"a.jpg", ftyp("heic", version, "mif1", "heic"), core.FamilyHEIF},
		{"a.jpg", ftyp("mif1", version, "heic", "mif1"), core.FamilyHEIF},
		{"a.heic", ftyp("avif", version, "mif1", "miaf"), core.FamilyAVIF},
		{"a.heic", ftyp("mif1", version, "avif", "miaf"), core.FamilyAVIF},
		{"a.jpg", ftyp("isom", "avif", "mp41"), core.FamilyJPEG},              // a video; the minor version is no brand
		{"a.jpg", append([]byte("BM"), make([]byte, 30)...), core.FamilyJPEG}, // two letters are no bitmap
		{"a.jpg", []byte("BM"), core.FamilyJPEG},
		{"a.heic", nil, core.FamilyHEIF},
		{"a.heic", []byte("hello"), core.FamilyHEIF},
		{"a.dng", []byte("II*\x00"), core.FamilyRAW}, // camera RAW is a TIFF inside
		{"a.cr3", ftyp("crx ", version, "isom"), core.FamilyRAW},
	} {
		path := write(t, c.name, c.head)
		if got := contentFamily(t.Context(), path); got != c.want {
			t.Errorf("%s starting %q is %q, want %q", c.name, c.head[:min(len(c.head), 16)], got, c.want)
		}
	}
	if got := contentFamily(t.Context(), filepath.Join(t.TempDir(), "gone.heic")); got != core.FamilyHEIF {
		t.Errorf("a file that is gone is %q, want its name's", got)
	}
}

func TestPhotoFormatDetectionLeavesTheSameHandleReadyForMetadata(t *testing.T) {
	path := write(t, "turned.heic", turnedJPEG(t, 6))
	f, family, err := openPhoto(t.Context(), path)
	if err != nil || f == nil {
		t.Fatalf("open photo: %v", err)
	}
	defer f.Close()
	if family != core.FamilyJPEG {
		t.Fatalf("family = %q, want JPEG", family)
	}
	if orientation := readPhotoEXIF(f, exifFormats[family]).orientation(); orientation != 6 {
		t.Fatalf("orientation from the same handle = %d, want 6", orientation)
	}
}

// redBlue is red on the left and blue on the right.
func redBlue() image.Image {
	return halves(300, 200, color.RGBA{R: 220, A: 255}, color.RGBA{B: 220, A: 255})
}

func TestAPhotoWithAnotherFormatsNameIsDecoded(t *testing.T) {
	ctx := t.Context()
	var bitmap, portable, photo bytes.Buffer
	if err := bmp.Encode(&bitmap, redBlue()); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&portable, redBlue()); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&photo, redBlue(), &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	d := Decoders{}
	for _, c := range []struct {
		name string
		data []byte
	}{
		{"bitmap.jpg", bitmap.Bytes()}, {"bitmap.png", bitmap.Bytes()},
		{"portable.bmp", portable.Bytes()}, {"portable.heic", portable.Bytes()}, {"portable.jxl", portable.Bytes()},
		{"photo.bmp", photo.Bytes()}, {"photo.heic", photo.Bytes()}, {"photo.jxl", photo.Bytes()},
	} {
		path := write(t, c.name, c.data)
		m, err := d.Metadata(ctx, path, core.KindPhoto)
		if err != nil || m.Width != 300 || m.Height != 200 {
			t.Errorf("%s: metadata %+v, %v", c.name, m, err)
		}
		im, err := d.Decode(ctx, path, core.KindPhoto, 1, 150)
		if err != nil || im.W != 150 || im.H != 100 {
			t.Errorf("%s: %dx%d, %v", c.name, im.W, im.H, err)
			continue
		}
		if r, _, b := im.at(2, 5); r < 180 || b > 60 {
			t.Errorf("%s: left is not red: r=%d b=%d", c.name, r, b)
		}
		if _, err := d.Thumbnail(ctx, path, core.KindPhoto, 1); err != nil {
			t.Errorf("%s: thumbnail: %v", c.name, err)
		}
		if _, err := d.Inspect(ctx, path, core.KindPhoto); err != nil {
			t.Errorf("%s: inspect: %v", c.name, err)
		}
	}
}

// turnedJPEG is redBlue as a camera held on its side saves it (EXIF
// orientation 6 or 8): 200x300 as shown.
func turnedJPEG(t *testing.T, orientation uint16) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, redBlue(), &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return withOrientation(buf.Bytes(), orientation)
}

// One whose name chose a decoder without its EXIF was shown on its side.
func TestAMisnamedPhotoIsTurnedUprightOnce(t *testing.T) {
	for _, orientation := range []uint16{6, 8} {
		turned := turnedJPEG(t, orientation)
		for _, name := range []string{"turned.jpg", "turned.bmp", "turned.heic", "turned.jxl", "turned.png"} {
			path := write(t, name, turned)
			m, err := Decoders{}.Metadata(t.Context(), path, core.KindPhoto)
			if err != nil || m.Orientation != int(orientation) || m.Width != 200 || m.Height != 300 {
				t.Errorf("%s at %d: metadata %+v, %v", name, orientation, m, err)
				continue
			}
			im, err := Decoders{}.Decode(t.Context(), path, core.KindPhoto, m.Orientation, 300)
			if err != nil || im.W != 200 || im.H != 300 {
				t.Errorf("%s at %d: decoded %dx%d, %v", name, orientation, im.W, im.H, err)
			}
		}
	}
}

func TestAMisnamedJPEGXLIsReadByItsOwnDecoder(t *testing.T) {
	ffmpeg := testenv.File(t, "ffmpeg", "ffmpeg.exe")
	d := Decoders{FFmpeg: ffmpeg, FFprobe: testenv.File(t, "ffmpeg", "ffprobe.exe"), JXL: testenv.File(t, "compress", "djxl.exe")}
	named := makeSample(t, ffmpeg, "picture.jxl", "-f", "lavfi", "-i", "color=red:size=300x200,format=rgb24", "-frames:v", "1", "-c:v", "libjxl")
	data, err := os.ReadFile(named)
	if err != nil {
		t.Fatal(err)
	}
	path := write(t, "picture.jpg", data)
	m, err := d.Metadata(t.Context(), path, core.KindPhoto)
	if err != nil || m.Width != 300 || m.Height != 200 {
		t.Fatalf("metadata: %+v, %v", m, err)
	}
	if im, err := d.Decode(t.Context(), path, core.KindPhoto, 1, 150); err != nil || im.W != 150 {
		t.Fatalf("decoded %dx%d, %v", im.W, im.H, err)
	}
}

// Output made when the name alone chose the decoder stands, except where the
// name chose one that read another family's file differently.
func TestOnlyMisreadPhotosAreDecodedAgainForTheirContent(t *testing.T) {
	turned := turnedJPEG(t, 6)
	for _, c := range []struct {
		name string
		want bool
	}{
		{"turned.jpg", true}, {"turned.png", true}, {"turned.bmp", false}, {"turned.heic", false}, {"turned.jxl", false},
	} {
		if got := DecodesAsAt(t.Context(), write(t, c.name, turned), BeforeContentVersion); got != c.want {
			t.Errorf("%s decodes as before: %v, want %v", c.name, got, c.want)
		}
	}
	if path := write(t, "a.jxl", []byte("\xff\x0a")); !DecodesAsAt(t.Context(), path, BeforeContentVersion) || DecodesAsAt(t.Context(), path, BeforeJXLColourVersion) {
		t.Error("a JPEG XL is judged by the wrong upgrade")
	}
}
