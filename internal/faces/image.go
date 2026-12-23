package faces

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"math"

	"github.com/rwcarlsen/goexif/exif"
	xdraw "golang.org/x/image/draw"
)

type point struct{ x, y float64 }

var reference = [5]point{
	{38.2946, 51.6963}, {73.5318, 51.5014}, {56.0252, 71.7366},
	{41.5493, 92.3655}, {70.7299, 92.2041},
}

func decodeOriented(data []byte) (image.Image, error) {
	src, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	orientation := 1
	if format == "jpeg" {
		if meta, err := exif.Decode(bytes.NewReader(data)); err == nil {
			if tag, err := meta.Get(exif.Orientation); err == nil && tag.Count > 0 {
				if n, err := tag.Int(0); err == nil && n >= 1 && n <= 8 {
					orientation = n
				}
			}
		}
	}
	if orientation == 1 {
		return src, nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := x, y
			switch orientation {
			case 2:
				dx = w - 1 - x
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dy = h - 1 - y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst, nil
}

// detectorInput preserves aspect ratio, pads on the bottom and right, and emits BGR NCHW.
func detectorInput(src image.Image) ([]float32, int, int, float64, float64) {
	b := src.Bounds()
	scale := math.Min(1, 1600/float64(max(b.Dx(), b.Dy())))
	w := max(1, int(math.Round(float64(b.Dx())*scale)))
	h := max(1, int(math.Round(float64(b.Dy())*scale)))
	pw, ph := (w+31)/32*32, (h+31)/32*32
	resized := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(resized, resized.Bounds(), src, b, xdraw.Src, nil)
	out := make([]float32, 3*pw*ph)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			p := resized.RGBAAt(x, y)
			i := y*pw + x
			out[i], out[pw*ph+i], out[2*pw*ph+i] = float32(p.B), float32(p.G), float32(p.R)
		}
	}
	return out, pw, ph, float64(b.Dx()) / float64(w), float64(b.Dy()) / float64(h)
}

// alignFace computes the least-squares orientation-preserving similarity transform.
func alignFace(src image.Image, landmarks [5]point) (*image.RGBA, error) {
	var s, d point
	for i := range landmarks {
		s.x += landmarks[i].x / 5
		s.y += landmarks[i].y / 5
		d.x += reference[i].x / 5
		d.y += reference[i].y / 5
	}
	var a, b, variance float64
	for i, p := range landmarks {
		x, y := p.x-s.x, p.y-s.y
		u, v := reference[i].x-d.x, reference[i].y-d.y
		a += x*u + y*v
		b += x*v - y*u
		variance += x*x + y*y
	}
	if variance < 1e-9 {
		return nil, fmt.Errorf("degenerate face landmarks")
	}
	a /= variance
	b /= variance
	det := a*a + b*b
	if det < 1e-12 || math.IsNaN(det) || math.IsInf(det, 0) {
		return nil, fmt.Errorf("invalid face alignment")
	}
	tx, ty := d.x-a*s.x+b*s.y, d.y-b*s.x-a*s.y
	dst := image.NewRGBA(image.Rect(0, 0, 112, 112))
	for y := 0; y < 112; y++ {
		for x := 0; x < 112; x++ {
			u, v := float64(x)-tx, float64(y)-ty
			sx, sy := (a*u+b*v)/det, (-b*u+a*v)/det
			dst.SetRGBA(x, y, bilinear(src, sx, sy))
		}
	}
	return dst, nil
}

func bilinear(src image.Image, x, y float64) color.RGBA {
	x0, y0 := int(math.Floor(x)), int(math.Floor(y))
	fx, fy := x-float64(x0), y-float64(y0)
	var channels [3]float64
	for j := 0; j < 2; j++ {
		for i := 0; i < 2; i++ {
			px, py := x0+i, y0+j
			if !image.Pt(px, py).In(src.Bounds()) {
				continue
			}
			r, g, b, _ := src.At(px, py).RGBA()
			weight := (1 - math.Abs(float64(i)-fx)) * (1 - math.Abs(float64(j)-fy))
			channels[0] += float64(r>>8) * weight
			channels[1] += float64(g>>8) * weight
			channels[2] += float64(b>>8) * weight
		}
	}
	return color.RGBA{uint8(math.Round(channels[0])), uint8(math.Round(channels[1])), uint8(math.Round(channels[2])), 255}
}

func recognitionInput(img *image.RGBA) []float32 {
	const n = 112 * 112
	out := make([]float32, 3*n)
	for y := 0; y < 112; y++ {
		for x := 0; x < 112; x++ {
			p := img.RGBAAt(x, y)
			i := y*112 + x
			out[i], out[n+i], out[2*n+i] = float32(p.R), float32(p.G), float32(p.B)
		}
	}
	return out
}
