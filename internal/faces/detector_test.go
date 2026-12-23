package faces

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"testing"
)

func TestPostprocessAndSuppression(t *testing.T) {
	outputs := make([][]float32, 12)
	for level, stride := range []int{8, 16, 32} {
		n := (32 / stride) * (32 / stride)
		outputs[level] = make([]float32, n)
		outputs[level+3] = make([]float32, n)
		outputs[level+6] = make([]float32, n*4)
		outputs[level+9] = make([]float32, n*10)
	}
	outputs[0][0], outputs[3][0] = 1, 1
	outputs[0][1], outputs[3][1] = .96, .96
	outputs[6][4] = -1
	found, err := postprocess(outputs, 32, 32)
	if err != nil || len(found) != 1 {
		t.Fatalf("suppressed candidates = %v, %v", found, err)
	}
	outputs[6] = outputs[6][:1]
	if _, err := postprocess(outputs, 32, 32); err == nil {
		t.Fatal("invalid output shape accepted")
	}
}

func TestAlignmentAndInput(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 112, 112))
	img.SetRGBA(56, 72, color.RGBA{R: 220, G: 90, B: 30, A: 255})
	aligned, err := alignFace(img, reference)
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := aligned.At(56, 72).RGBA()
	if r>>8 != 220 || g>>8 != 90 || b>>8 != 30 {
		t.Fatalf("identity alignment pixel = %d, %d, %d", r>>8, g>>8, b>>8)
	}
	if _, err := alignFace(img, [5]point{}); err == nil {
		t.Fatal("degenerate alignment accepted")
	}
	tensor, w, h, _, _ := detectorInput(img)
	index := 72*w + 56
	if w != 128 || h != 128 || tensor[index] != 30 || tensor[w*h+index] != 90 || tensor[2*w*h+index] != 220 {
		t.Fatal("unexpected YuNet BGR input")
	}
	recognition := recognitionInput(img)
	if recognition[72*112+56] != 220 || recognition[112*112+72*112+56] != 90 {
		t.Fatal("unexpected SFace RGB input")
	}
}

func TestDecodeOrientedJPEG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x * 70), G: uint8(y * 120), A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, src, nil); err != nil {
		t.Fatal(err)
	}
	// EXIF orientation 6: rotate 90 degrees clockwise.
	exif := []byte{0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0,
		'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0,
		6, 0, 0, 0, 0, 0, 0, 0}
	raw := encoded.Bytes()
	data := append(append(append([]byte{}, raw[:2]...), exif...), raw[2:]...)
	original, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := decodeOriented(data)
	if err != nil || rotated.Bounds().Dx() != 2 || rotated.Bounds().Dy() != 3 {
		t.Fatalf("oriented image = %v, %v", rotated, err)
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			if original.At(x, y) != rotated.At(1-y, x) {
				r1, g1, b1, _ := original.At(x, y).RGBA()
				r2, g2, b2, _ := rotated.At(1-y, x).RGBA()
				if r1>>8 != r2>>8 || g1>>8 != g2>>8 || b1>>8 != b2>>8 {
					t.Fatalf("orientation failed at %d,%d", x, y)
				}
			}
		}
	}
}

func TestRealModels(t *testing.T) {
	runtime, model, photo := os.Getenv("TEST_FACE_RUNTIME_DIR"), os.Getenv("TEST_FACE_MODEL_DIR"), os.Getenv("TEST_FACE_PHOTO")
	if runtime == "" || model == "" || photo == "" {
		t.Skip("set TEST_FACE_RUNTIME_DIR, TEST_FACE_MODEL_DIR and TEST_FACE_PHOTO")
	}
	detector, err := Load(runtime, model, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer detector.Close()
	data, err := os.ReadFile(photo)
	if err != nil {
		t.Fatal(err)
	}
	found, err := detector.Detect(context.Background(), data)
	if err != nil || len(found) != 1 {
		t.Fatalf("real model detected %d faces, error %v", len(found), err)
	}
	f := found[0]
	if f.Bounds.Empty() || len(f.Embedding) != 128 || len(f.Crop) == 0 {
		t.Fatalf("invalid face output: bounds=%v embedding=%d crop=%d", f.Bounds, len(f.Embedding), len(f.Crop))
	}
	var sum float64
	for _, v := range f.Embedding {
		sum += float64(v) * float64(v)
	}
	if math.Abs(sum-1) > 0.0001 {
		t.Fatalf("embedding is not normalized: %v", sum)
	}
	again, err := detector.Detect(context.Background(), data)
	if err != nil || len(again) != 1 {
		t.Fatalf("repeat detection = %d, %v", len(again), err)
	}
	var cosine float64
	for i := range f.Embedding {
		cosine += float64(f.Embedding[i]) * float64(again[0].Embedding[i])
	}
	if cosine < .999 {
		t.Fatalf("same face similarity = %v", cosine)
	}
}
