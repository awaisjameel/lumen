package ai

import (
	"image"
	"slices"
	"testing"
)

func testPixels(w, h int) []byte {
	pix := make([]byte, 3*w*h)
	for i := range pix {
		pix[i] = byte(i*37 + i/23)
	}
	return pix
}

func TestDetectorsRoundBeforeConvertingRGBToTheirInputScales(t *testing.T) {
	// A two-pixel box and a three-pixel box exercise both kinds of rounding.
	pix := []byte{0, 10, 254, 1, 11, 255, 30, 120, 180, 31, 121, 181, 31, 121, 181}
	want := []float32{255, 181, 0, 0, 11, 121, 0, 0, 1, 31, 0, 0}
	if got := faceDetectorInput(pix, 5, 1, 2, 1, 2); !slices.Equal(got, want) {
		t.Fatalf("face input = %v, want %v", got, want)
	}
	got := textDetectorInput(pix, 5, 1, 2, 1)
	mean := [3]float32{0.485, 0.456, 0.406}
	std := [3]float32{0.229, 0.224, 0.225}
	for i, v := range []float32{255, 181, 11, 121, 1, 31} {
		c := i / 2
		if expected := (v/255 - mean[c]) / std[c]; got[i] != expected {
			t.Fatalf("text input[%d] = %v, want %v", i, got[i], expected)
		}
	}
}

func TestTextLinesReadOnlyTheirBoxAndLeaveBatchPaddingUntouched(t *testing.T) {
	const width = 120
	const plane = width * ocrRecHeight
	// The crop touches the last pixel of a wider image. Colours outside it
	// must never bleed in, even when interpolation reaches the right edge.
	for _, height := range []int{24, 48, 96} {
		w, h := 2*height+7, height+3
		pix := make([]byte, w*h*3)
		box := image.Rect(7, 3, w, h)
		for y := box.Min.Y; y < h; y++ {
			for x := box.Min.X; x < w; x++ {
				i := (y*w + x) * 3
				pix[i], pix[i+1], pix[i+2] = 23, 100, 220
			}
		}
		dst := make([]float32, 6*plane)
		for i := range dst {
			dst[i] = 2
		}
		cropInto(dst, width, pix, w, box)
		for i, v := range dst {
			want := float32(2)
			if i < 3*plane && i%width < 2*ocrRecHeight {
				want = [3]float32{220, 100, 23}[i/plane]/127.5 - 1
			}
			if v != want {
				t.Fatalf("height %d, input[%d] = %v, want %v", height, i, v, want)
			}
		}
	}
}

func TestPreparingATextLineNeedsOnlyTheBatchBuffer(t *testing.T) {
	pix := testPixels(640, 128)
	dst := make([]float32, 3*ocrRecMinW*ocrRecHeight)
	if n := testing.AllocsPerRun(10, func() { cropInto(dst, ocrRecMinW, pix, 640, image.Rect(20, 10, 180, 42)) }); n != 0 {
		t.Fatalf("allocated %v times per text line", n)
	}
}

func BenchmarkModelPixels(b *testing.B) {
	for _, tc := range []struct {
		name string
		w, h int
	}{
		{"FaceSmall", 320, 240},
		{"FaceExact", 640, 480},
		{"FaceLarge", 2048, 1536},
		{"Document", 1440, 2560},
		{"TextLine", 768, 960},
	} {
		b.Run(tc.name, func(b *testing.B) {
			pix := testPixels(tc.w, tc.h)
			line := make([]float32, 3*ocrRecMinW*ocrRecHeight)
			box := image.Rect(32, 55, 350, 87)
			b.ReportAllocs()
			for b.Loop() {
				switch tc.name {
				case "Document":
					textDetectorInput(pix, tc.w, tc.h, 544, 960)
				case "TextLine":
					cropInto(line, ocrRecMinW, pix, tc.w, box)
				default:
					faceDetectorInput(pix, tc.w, tc.h, 640, 480, 640)
				}
			}
		})
	}
}
