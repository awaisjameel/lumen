package media

import (
	"testing"

	"lumen/internal/core"
)

// BenchmarkPhotoMetadata reads the same files through the indexer's decoder.
// The warm files isolate per-photo work from the drive's cold read time.
func BenchmarkPhotoMetadata(b *testing.B) {
	for _, file := range []string{"gopro.jpg", "calendar.png"} {
		b.Run(file, func(b *testing.B) {
			d := Decoders{}
			ctx := b.Context()
			path := "testdata/" + file
			b.ReportAllocs()
			for b.Loop() {
				m, err := d.Metadata(ctx, path, core.KindPhoto)
				if err != nil || m.Width == 0 || m.Height == 0 {
					b.Fatalf("read metadata: %+v, %v", m, err)
				}
			}
		})
	}
}
