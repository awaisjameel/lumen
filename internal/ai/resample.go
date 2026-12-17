package ai

// rgbImage can view a text line in the original without copying its rows.
// The stride is the distance in pixels between consecutive row starts.
type rgbImage struct {
	pix          []byte
	w, h, stride int
}

// Each model takes planar BGR with its own conversion from rounded bytes.
// The text recogniser uses the same range as the image encoder.
type bgrScale [3][256]float32

var (
	faceScale = func() (t bgrScale) {
		for i := range 256 {
			t[0][i], t[1][i], t[2][i] = float32(i), float32(i), float32(i)
		}
		return t
	}()
	textScale = func() (t bgrScale) {
		mean := [3]float32{0.485, 0.456, 0.406}
		std := [3]float32{0.229, 0.224, 0.225}
		for c := range t {
			for i := range 256 {
				t[c][i] = (float32(i)/255 - mean[c]) / std[c]
			}
		}
		return t
	}()
	lineScale = bgrScale{pixelScale, pixelScale, pixelScale}
)

// bilinear samples an RGB image at (x, y); outside it is black.
func (src rgbImage) bilinear(x, y float64) [3]float64 {
	pix, w, h := src.pix, src.w, src.h
	if x < 0 || y < 0 || x > float64(w-1) || y > float64(h-1) {
		return [3]float64{}
	}
	x0, y0 := int(x), int(y)
	fx, fy := x-float64(x0), y-float64(y0)
	// The four neighbours (repeating the last row or column at the edge),
	// and their weights.
	dx, dy := 3, 3*src.stride
	if x0 == w-1 {
		dx = 0
	}
	if y0 == h-1 {
		dy = 0
	}
	i := (y0*src.stride + x0) * 3
	w00, w10, w01, w11 := (1-fx)*(1-fy), fx*(1-fy), (1-fx)*fy, fx*fy
	var c [3]float64
	for ch := range 3 {
		c[ch] = float64(pix[i+ch])*w00 + float64(pix[i+dx+ch])*w10 + float64(pix[i+dy+ch])*w01 + float64(pix[i+dy+dx+ch])*w11
	}
	return c
}

// writeBGR resizes straight into the top left dw by dh pixels of a model's
// width by height input, leaving its padding alone. Round to bytes before
// normalising, just as for a separate resized RGB image.
func (src rgbImage) writeBGR(dst []float32, width, height, dw, dh int, scale *bgrScale) {
	plane := width * height
	blue, green, red := dst[:plane], dst[plane:2*plane], dst[2*plane:3*plane]
	put := func(i int, r, g, b byte) {
		blue[i], green[i], red[i] = scale[0][b], scale[1][g], scale[2][r]
	}
	if dw == src.w && dh == src.h {
		for y := range dh {
			row := src.pix[y*src.stride*3:][:dw*3]
			for x := range dw {
				i, j := y*width+x, 3*x
				put(i, row[j], row[j+1], row[j+2])
			}
		}
		return
	}
	sx, sy := float64(src.w)/float64(dw), float64(src.h)/float64(dh)
	if sx <= 1 && sy <= 1 {
		for y := range dh {
			fy := max(0, min(float64(src.h-1), (float64(y)+0.5)*sy-0.5))
			for x := range dw {
				fx := max(0, min(float64(src.w-1), (float64(x)+0.5)*sx-0.5))
				c := src.bilinear(fx, fy)
				i := y*width + x
				put(i, byte(c[0]+0.5), byte(c[1]+0.5), byte(c[2]+0.5))
			}
		}
		return
	}
	// Average the covered pixels when shrinking so small faces survive.
	for y := range dh {
		y0 := int(float64(y) * sy)
		y1 := max(y0+1, min(src.h, int(float64(y+1)*sy)))
		for x := range dw {
			x0 := int(float64(x) * sx)
			x1 := max(x0+1, min(src.w, int(float64(x+1)*sx)))
			var r, g, b uint
			for yy := y0; yy < y1; yy++ {
				row := src.pix[(yy*src.stride+x0)*3 : (yy*src.stride+x1)*3]
				for i := 0; i+2 < len(row); i += 3 {
					r, g, b = r+uint(row[i]), g+uint(row[i+1]), b+uint(row[i+2])
				}
			}
			n := uint((x1 - x0) * (y1 - y0))
			i := y*width + x
			put(i, byte((r+n/2)/n), byte((g+n/2)/n), byte((b+n/2)/n))
		}
	}
}
