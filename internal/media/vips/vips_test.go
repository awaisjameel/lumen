package vips

import "testing"

func TestPixelValidationRejectsOverflowingDimensions(t *testing.T) {
	if err := checkPixels(make([]byte, 12), 1<<62+1, 4, 3); err == nil {
		t.Fatal("overflowing dimensions accepted a short pixel buffer")
	}
}

func TestAFailureIsNeverBlamedOnAnotherFilesMessage(t *testing.T) {
	const path = `D:\Photos\mine.jpg`
	other := `VipsForeignLoad: "D:\Photos\other.jpg" is not a known file format` + "\n"
	for _, c := range []struct{ log, path, want string }{
		{"", path, unreadable},
		{other, path, unreadable},
		{other + "mine.jpg: bad seek to 293640\n", path, "mine.jpg: bad seek to 293640"},
		{other + "gifload: no frames in GIF\n", path, "gifload: no frames in GIF"},
		{"VipsJpeg: first\nVipsJpeg: second\n", path, "VipsJpeg: first"},
		{"\n\nVipsJpeg: out of order\n", "", "VipsJpeg: out of order"},
	} {
		if got := errorLine(c.log, c.path); got != c.want {
			t.Errorf("errorLine(%q, %q) = %q, want %q", c.log, c.path, got, c.want)
		}
	}
}
