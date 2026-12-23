// Package faces provides opt-in, local YuNet face detection and SFace embeddings.
package faces

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/andrewl/fast-fotos/internal/onnxruntime"
	ort "github.com/yalue/onnxruntime_go"
)

type Face struct {
	Bounds    image.Rectangle
	Embedding []float32
	Crop      []byte
}

type Detector interface {
	Detect(context.Context, []byte) ([]Face, error)
	Close() error
	ModelID() string
}

const (
	detectionModel   = "face_detection_yunet_2026may.onnx"
	recognitionModel = "face_recognition_sface_2021dec.onnx"
	confidence       = 0.9
	nmsThreshold     = 0.3
)

var outputNames = []string{"cls_8", "cls_16", "cls_32", "obj_8", "obj_16", "obj_32", "bbox_8", "bbox_16", "bbox_32", "kps_8", "kps_16", "kps_32"}

type ONNXDetector struct {
	detector, recognizer                             *ort.DynamicAdvancedSession
	detectInput, recognitionInput, recognitionOutput string
	id                                               string
	mu                                               sync.Mutex
	closed                                           bool
}

func Load(runtimeDir, modelDir string, intra, inter int) (*ONNXDetector, error) {
	if err := onnxruntime.Initialize(runtimeDir); err != nil {
		return nil, err
	}
	detectPath, recognizePath := filepath.Join(modelDir, detectionModel), filepath.Join(modelDir, recognitionModel)
	hash := sha256.New()
	for _, path := range []string{detectPath, recognizePath} {
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("open face model: %w", err)
		}
		_, err = io.Copy(hash, f)
		closeErr := f.Close()
		if err != nil {
			return nil, fmt.Errorf("hash face model: %w", err)
		}
		if closeErr != nil {
			return nil, closeErr
		}
	}
	// Processing version is included so changed preprocessing invalidates old embeddings.
	fmt.Fprint(hash, "fast-fotos-faces-v1")
	di, _, err := ort.GetInputOutputInfo(detectPath)
	if err != nil {
		return nil, fmt.Errorf("inspect YuNet: %w", err)
	}
	ri, ro, err := ort.GetInputOutputInfo(recognizePath)
	if err != nil {
		return nil, fmt.Errorf("inspect SFace: %w", err)
	}
	if len(di) != 1 || len(ri) != 1 || len(ro) != 1 {
		return nil, fmt.Errorf("unexpected face model input/output count")
	}
	opts, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer opts.Destroy()
	if err := opts.SetIntraOpNumThreads(intra); err != nil {
		return nil, err
	}
	if err := opts.SetInterOpNumThreads(inter); err != nil {
		return nil, err
	}
	det, err := ort.NewDynamicAdvancedSession(detectPath, []string{di[0].Name}, outputNames, opts)
	if err != nil {
		return nil, fmt.Errorf("load YuNet: %w", err)
	}
	rec, err := ort.NewDynamicAdvancedSession(recognizePath, []string{ri[0].Name}, []string{ro[0].Name}, opts)
	if err != nil {
		det.Destroy()
		return nil, fmt.Errorf("load SFace: %w", err)
	}
	return &ONNXDetector{detector: det, recognizer: rec, detectInput: di[0].Name,
		recognitionInput: ri[0].Name, recognitionOutput: ro[0].Name, id: fmt.Sprintf("faces:%x", hash.Sum(nil))}, nil
}

func (d *ONNXDetector) ModelID() string { return d.id }

func (d *ONNXDetector) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	err1, err2 := d.detector.Destroy(), d.recognizer.Destroy()
	if err1 != nil {
		return err1
	}
	return err2
}

type candidate struct {
	x1, y1, x2, y2 float64
	landmarks      [5]point
	score          float64
}

func postprocess(out [][]float32, w, h int) ([]candidate, error) {
	if len(out) != 12 {
		return nil, fmt.Errorf("YuNet: expected 12 outputs")
	}
	var candidates []candidate
	for level, stride := range []int{8, 16, 32} {
		cols, rows := w/stride, h/stride
		n := cols * rows
		if len(out[level]) != n || len(out[level+3]) != n || len(out[level+6]) != n*4 || len(out[level+9]) != n*10 {
			return nil, fmt.Errorf("YuNet: unexpected output dimensions at stride %d", stride)
		}
		for i := 0; i < n; i++ {
			cls := math.Max(0, math.Min(1, float64(out[level][i])))
			obj := math.Max(0, math.Min(1, float64(out[level+3][i])))
			score := math.Sqrt(cls * obj)
			if !(score >= confidence) {
				continue
			}
			b := out[level+6][i*4 : i*4+4]
			cx := (float64(i%cols) + float64(b[0])) * float64(stride)
			cy := (float64(i/cols) + float64(b[1])) * float64(stride)
			bw, bh := math.Exp(float64(b[2]))*float64(stride), math.Exp(float64(b[3]))*float64(stride)
			if math.IsInf(bw, 0) || math.IsInf(bh, 0) || math.IsNaN(cx+cy+bw+bh) || bw <= 0 || bh <= 0 {
				continue
			}
			c := candidate{x1: cx - bw/2, y1: cy - bh/2, x2: cx + bw/2, y2: cy + bh/2, score: score}
			k := out[level+9][i*10 : i*10+10]
			valid := true
			for j := range c.landmarks {
				c.landmarks[j] = point{(float64(k[j*2]) + float64(i%cols)) * float64(stride), (float64(k[j*2+1]) + float64(i/cols)) * float64(stride)}
				if math.IsNaN(c.landmarks[j].x+c.landmarks[j].y) || math.IsInf(c.landmarks[j].x, 0) || math.IsInf(c.landmarks[j].y, 0) {
					valid = false
				}
			}
			if valid {
				candidates = append(candidates, c)
			}
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	if len(candidates) > 5000 {
		candidates = candidates[:5000]
	}
	kept := make([]candidate, 0, len(candidates))
	for _, c := range candidates {
		suppress := false
		for _, k := range kept {
			inter := math.Max(0, math.Min(c.x2, k.x2)-math.Max(c.x1, k.x1)) * math.Max(0, math.Min(c.y2, k.y2)-math.Max(c.y1, k.y1))
			union := (c.x2-c.x1)*(c.y2-c.y1) + (k.x2-k.x1)*(k.y2-k.y1) - inter
			if union > 0 && inter/union > nmsThreshold {
				suppress = true
				break
			}
		}
		if !suppress {
			kept = append(kept, c)
		}
	}
	return kept, nil
}

func destroyValues(values []ort.Value) {
	for _, value := range values {
		if value != nil {
			_ = value.Destroy()
		}
	}
}

func normalize(data []float32) ([]float32, error) {
	var sum float64
	for _, v := range data {
		sum += float64(v) * float64(v)
	}
	if sum <= 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return nil, fmt.Errorf("invalid SFace embedding")
	}
	n := math.Sqrt(sum)
	out := make([]float32, len(data))
	for i, v := range data {
		out[i] = float32(float64(v) / n)
	}
	return out, nil
}

func (d *ONNXDetector) Detect(ctx context.Context, data []byte) ([]Face, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img, err := decodeOriented(data)
	if err != nil {
		return nil, err
	}
	input, w, h, sx, sy := detectorInput(img)
	t, err := ort.NewTensor(ort.NewShape(1, 3, int64(h), int64(w)), input)
	if err != nil {
		return nil, err
	}
	defer t.Destroy()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, fmt.Errorf("face detector is closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	values := make([]ort.Value, 12)
	err = d.detector.Run([]ort.Value{t}, values)
	defer destroyValues(values)
	if err != nil {
		return nil, fmt.Errorf("run YuNet: %w", err)
	}
	outputs := make([][]float32, len(values))
	for i, v := range values {
		tensor, ok := v.(*ort.Tensor[float32])
		if !ok {
			return nil, fmt.Errorf("YuNet output %s has unexpected type %T", outputNames[i], v)
		}
		outputs[i] = tensor.GetData()
	}
	candidates, err := postprocess(outputs, w, h)
	if err != nil {
		return nil, err
	}
	var faces []Face
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		bounds := image.Rect(int(math.Floor(c.x1*sx)), int(math.Floor(c.y1*sy)), int(math.Ceil(c.x2*sx)), int(math.Ceil(c.y2*sy))).Intersect(img.Bounds())
		if bounds.Empty() {
			continue
		}
		for i := range c.landmarks {
			c.landmarks[i].x *= sx
			c.landmarks[i].y *= sy
		}
		aligned, err := alignFace(img, c.landmarks)
		if err != nil {
			continue
		}
		embedding, err := d.embed(aligned)
		if err != nil {
			return nil, err
		}
		var crop bytes.Buffer
		if err := jpeg.Encode(&crop, aligned, &jpeg.Options{Quality: 85}); err != nil {
			return nil, err
		}
		faces = append(faces, Face{Bounds: bounds, Embedding: embedding, Crop: crop.Bytes()})
	}
	return faces, nil
}

func (d *ONNXDetector) embed(img *image.RGBA) ([]float32, error) {
	t, err := ort.NewTensor(ort.NewShape(1, 3, 112, 112), recognitionInput(img))
	if err != nil {
		return nil, err
	}
	defer t.Destroy()
	output := make([]ort.Value, 1)
	defer destroyValues(output)
	if err := d.recognizer.Run([]ort.Value{t}, output); err != nil {
		return nil, fmt.Errorf("run SFace: %w", err)
	}
	result, ok := output[0].(*ort.Tensor[float32])
	if !ok {
		return nil, fmt.Errorf("unexpected SFace output %T", output[0])
	}
	if len(result.GetData()) != 128 {
		return nil, fmt.Errorf("unexpected SFace embedding length %d", len(result.GetData()))
	}
	return normalize(result.GetData())
}
