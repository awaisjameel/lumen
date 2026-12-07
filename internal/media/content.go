package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"lumen/internal/core"
)

// contentHead is how much of a photo contentFamily reads: enough for every
// signature below and the brands an ISO media file lists first.
const contentHead = 64

// jxlContainer starts a JPEG XL kept in boxes rather than as a bare stream.
var jxlContainer = []byte("\x00\x00\x00\x0cJXL \x0d\x0a\x87\x0a")

// openPhoto identifies the format and leaves the same file ready for metadata
// reads. The family falls back to the name when the header cannot identify it.
// Camera RAW uses its own decoder and needs no handle here: most RAW files
// start like TIFFs, which their first bytes cannot tell from a picture.
func openPhoto(ctx context.Context, path string) (file *os.File, family core.Family, err error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	named := core.FamilyOf(path)
	if named == core.FamilyRAW {
		return nil, named, nil
	}
	f, err := core.OpenShared(path)
	if err != nil {
		return nil, named, err
	}
	var head [contentHead]byte
	n, err := f.ReadAt(head[:], 0)
	if err == nil || errors.Is(err, io.EOF) {
		if family := signature(head[:n]); family != "" {
			return f, family, nil
		}
	}
	return f, named, nil // The selected decoder reports any read failure.
}

// contentFamily identifies the decoder where the caller needs no photo handle.
func contentFamily(ctx context.Context, path string) core.Family {
	f, family, _ := openPhoto(ctx, path)
	if f != nil {
		_ = f.Close()
	}
	return family
}

// signature is the photo family that starts as head does; "" if none does.
func signature(head []byte) core.Family {
	starts := func(prefix string) bool { return bytes.HasPrefix(head, []byte(prefix)) }
	switch {
	case starts("\xff\xd8\xff"):
		return core.FamilyJPEG
	case starts("\x89PNG\r\n\x1a\n"):
		return core.FamilyPNG
	case starts("GIF87a"), starts("GIF89a"):
		return core.FamilyGIF
	case starts("II*\x00"), starts("MM\x00*"):
		return core.FamilyTIFF
	case starts("\xff\x0a"), bytes.HasPrefix(head, jxlContainer):
		return core.FamilyJXL
	case starts("RIFF") && len(head) >= 12 && string(head[8:12]) == "WEBP":
		return core.FamilyWebP
	case starts("BM") && bitmapHeader(head):
		return core.FamilyBMP
	case len(head) >= 12 && string(head[4:8]) == "ftyp":
		return brandFamily(head)
	}
	return ""
}

// bitmapHeader reports whether a file starting "BM" goes on as a bitmap
// does: two letters alone could start anything.
func bitmapHeader(head []byte) bool {
	if len(head) < 18 {
		return false
	}
	switch binary.LittleEndian.Uint32(head[14:]) {
	case 12, 40, 52, 56, 64, 108, 124: // the sizes a bitmap's second header has had
		return true
	}
	return false
}

// brandFamily tells the photos kept in ISO media files apart by the brands
// the file lists. An AVIF also lists the brands every HEIF still image does,
// so its own decide.
func brandFamily(head []byte) core.Family {
	end := len(head)
	if size := binary.BigEndian.Uint32(head); size >= 12 && size < uint32(len(head)) {
		end = int(size)
	}
	heif := false
	for at := 8; at+4 <= end; at += 4 {
		if at == 12 {
			continue // the minor version, between the major brand and the rest
		}
		switch string(head[at : at+4]) {
		case "avif", "avis":
			return core.FamilyAVIF
		case "heic", "heix", "heim", "heis", "hevc", "hevx", "mif1", "msf1":
			heif = true
		}
	}
	if heif {
		return core.FamilyHEIF
	}
	return ""
}
