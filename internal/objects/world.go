package objects

import (
	"bufio"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

const worldConfidence = 0.25

type WorldDetector struct {
	session    *ort.DynamicAdvancedSession
	categories []string
	embeddings []float32
	id         string
	mu         sync.Mutex
}

func LoadWorldDetector(runtimeDir, modelDir string, intra, inter int) (*WorldDetector, error) {
	if err := initializeRuntime(runtimeDir); err != nil {
		return nil, err
	}
	categories, err := readWorldCategories(filepath.Join(modelDir, "categories.txt"))
	if err != nil {
		return nil, err
	}
	tokenizer, err := loadCLIPTokenizer(filepath.Join(modelDir, "vocab.json"), filepath.Join(modelDir, "merges.txt"))
	if err != nil {
		return nil, fmt.Errorf("load CLIP tokenizer: %w", err)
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
	text, err := ort.NewDynamicAdvancedSession(filepath.Join(modelDir, "clip-text.onnx"), []string{"input_ids"}, []string{"text_embeds"}, opts)
	if err != nil {
		return nil, fmt.Errorf("load CLIP text model: %w", err)
	}
	embeddings, err := worldEmbeddings(text, tokenizer, categories)
	_ = text.Destroy()
	if err != nil {
		return nil, err
	}
	modelPath := filepath.Join(modelDir, "yoloworld.onnx")
	session, err := ort.NewDynamicAdvancedSession(modelPath, []string{"images", "txt_feats"}, []string{"output0"}, opts)
	if err != nil {
		return nil, fmt.Errorf("load YOLO-World model: %w", err)
	}
	hash := sha256.New()
	for _, path := range []string{modelPath, filepath.Join(modelDir, "clip-text.onnx"), filepath.Join(modelDir, "vocab.json"), filepath.Join(modelDir, "merges.txt")} {
		f, err := os.Open(path)
		if err != nil {
			session.Destroy()
			return nil, err
		}
		_, err = io.Copy(hash, f)
		f.Close()
		if err != nil {
			session.Destroy()
			return nil, err
		}
	}
	fmt.Fprintf(hash, "world-v1:%.2f:%q", worldConfidence, categories)
	return &WorldDetector{session: session, categories: categories, embeddings: embeddings, id: fmt.Sprintf("world:%x", hash.Sum(nil))}, nil
}

func readWorldCategories(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open YOLO-World categories: %w", err)
	}
	defer f.Close()
	var categories []string
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key := strings.ToLower(line)
		if seen[key] {
			return nil, fmt.Errorf("duplicate YOLO-World category %q", line)
		}
		seen[key] = true
		categories = append(categories, line)
		if len(categories) > 256 {
			return nil, fmt.Errorf("YOLO-World supports at most 256 categories")
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(categories) == 0 {
		return nil, fmt.Errorf("YOLO-World categories list is empty")
	}
	return categories, nil
}

func worldEmbeddings(session *ort.DynamicAdvancedSession, tokenizer *clipTokenizer, categories []string) ([]float32, error) {
	embeddings := make([]float32, 0, len(categories)*512)
	for start := 0; start < len(categories); start += 8 {
		batch := categories[start:min(start+8, len(categories))]
		ids := make([]int64, len(batch)*77)
		for i, category := range batch {
			for j := 0; j < 77; j++ {
				ids[i*77+j] = 49407
			}
			tokens, err := tokenizer.encode(category)
			if err != nil {
				return nil, err
			}
			copy(ids[i*77:], tokens)
		}
		input, err := ort.NewTensor(ort.NewShape(int64(len(batch)), 77), ids)
		if err != nil {
			return nil, err
		}
		outputs := make([]ort.Value, 1)
		err = session.Run([]ort.Value{input}, outputs)
		input.Destroy()
		if err != nil {
			return nil, fmt.Errorf("encode YOLO-World categories: %w", err)
		}
		out, ok := outputs[0].(*ort.Tensor[float32])
		if !ok || len(out.GetData()) != len(batch)*512 {
			outputs[0].Destroy()
			return nil, fmt.Errorf("unexpected CLIP embedding output")
		}
		for i := range batch {
			vector := out.GetData()[i*512 : (i+1)*512]
			var norm float64
			for _, value := range vector {
				norm += float64(value) * float64(value)
			}
			if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
				outputs[0].Destroy()
				return nil, fmt.Errorf("invalid CLIP embedding")
			}
			norm = math.Sqrt(norm)
			for _, value := range vector {
				embeddings = append(embeddings, float32(float64(value)/norm))
			}
		}
		outputs[0].Destroy()
	}
	return embeddings, nil
}

func (d *WorldDetector) DetectionID() string { return d.id }
func (d *WorldDetector) Close() error        { return d.session.Destroy() }

func (d *WorldDetector) Detect(ctx context.Context, data []byte) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	input, err := yoloImageInput(data)
	if err != nil {
		return nil, err
	}
	imageTensor, err := ort.NewTensor(ort.NewShape(1, 3, 640, 640), input)
	if err != nil {
		return nil, err
	}
	defer imageTensor.Destroy()
	textTensor, err := ort.NewTensor(ort.NewShape(1, int64(len(d.categories)), 512), d.embeddings)
	if err != nil {
		return nil, err
	}
	defer textTensor.Destroy()
	outputs := make([]ort.Value, 1)
	d.mu.Lock()
	err = d.session.Run([]ort.Value{imageTensor, textTensor}, outputs)
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	defer outputs[0].Destroy()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return nil, fmt.Errorf("unexpected YOLO-World output type")
	}
	return worldLabels(out.GetData(), out.GetShape(), d.categories)
}

func worldLabels(data []float32, shape ort.Shape, categories []string) ([]string, error) {
	fields := len(categories) + 4
	if len(shape) != 3 || shape[0] != 1 || shape[1] != int64(fields) || shape[2] <= 0 || int(shape[2])*fields != len(data) {
		return nil, fmt.Errorf("unexpected YOLO-World output shape %v", shape)
	}
	anchors := int(shape[2])
	found := make([]bool, len(categories))
	for i := range categories {
		for _, score := range data[(i+4)*anchors : (i+5)*anchors] {
			if score >= worldConfidence && score <= 1 {
				found[i] = true
				break
			}
		}
	}
	var result []string
	for i, category := range categories {
		if found[i] {
			result = append(result, category)
		}
	}
	return result, nil
}
