package index

import (
	"testing"

	"lumen/internal/media"
)

func TestDecodedPhotosAreTakenOnceAndBounded(t *testing.T) {
	var d decoded
	im := media.Image{Pix: make([]byte, 3), W: 1, H: 1}
	d.reserve(1, 6)(im)
	if _, ok := d.take(1, 1); ok {
		t.Fatal("a photo turned upright by another orientation was taken")
	}
	d.reserve(1, 6)(im)
	if _, ok := d.take(1, 6); !ok {
		t.Fatal("kept photo not taken")
	}
	if _, ok := d.take(1, 6); ok {
		t.Fatal("photo taken twice")
	}

	var finish []func(media.Image)
	for id := range int64(decodedMax) {
		finish = append(finish, d.reserve(id+10, 1))
	}
	if d.reserve(99, 1) != nil || len(d.ids()) != 0 {
		t.Fatal("unwritten thumbnails must take slots without being offered to the faces stage")
	}
	for _, keep := range finish {
		keep(im)
	}
	if n := len(d.ids()); n != decodedMax {
		t.Fatalf("%d photos kept, want %d", n, decodedMax)
	}
	d.clear()
	if d.reserve(100, 1) == nil || len(d.ids()) != 0 {
		t.Fatal("clear left photos")
	}
}

func TestClearedAndFailedPixelReservationsLeaveRoom(t *testing.T) {
	var d decoded
	im := media.Image{Pix: make([]byte, 3), W: 1, H: 1}
	retired := d.reserve(1, 6)
	d.clear()
	current := d.reserve(1, 1)
	retired(im)
	if len(d.ids()) != 0 {
		t.Fatal("an earlier thumbnail filled a new reservation")
	}
	current(media.Image{})
	if d.reserve(1, 6) == nil {
		t.Fatal("a failed write kept its reservation")
	}
}
