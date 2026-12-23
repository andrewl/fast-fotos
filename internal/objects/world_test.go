package objects

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

func TestCLIPTokenizer(t *testing.T) {
	dir := t.TempDir()
	vocab := map[string]int64{
		"<|startoftext|>": 49406, "<|endoftext|>": 49407,
		"cat</w>": 1, "dog</w>": 2,
	}
	data, err := json.Marshal(vocab)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vocab.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	merges := "#version: 0.2\nc a\nca t</w>\nd o\ndo g</w>\n"
	if err := os.WriteFile(filepath.Join(dir, "merges.txt"), []byte(merges), 0600); err != nil {
		t.Fatal(err)
	}
	tokenizer, err := loadCLIPTokenizer(filepath.Join(dir, "vocab.json"), filepath.Join(dir, "merges.txt"))
	if err != nil {
		t.Fatal(err)
	}
	ids, err := tokenizer.encode("  CAT   dog ")
	if err != nil || !reflect.DeepEqual(ids, []int64{49406, 1, 2, 49407}) {
		t.Fatalf("tokens = %v, %v", ids, err)
	}
}

func TestWorldLabels(t *testing.T) {
	categories := []string{"Castle", "Bird"}
	data := make([]float32, 6*3)
	data[4*3+1] = 0.3
	data[5*3+2] = 0.1
	got, err := worldLabels(data, ort.Shape{1, 6, 3}, categories)
	if err != nil || !reflect.DeepEqual(got, []string{"Castle"}) {
		t.Fatalf("labels = %v, %v", got, err)
	}
	if _, err := worldLabels(data[:1], ort.Shape{1, 6, 3}, categories); err == nil {
		t.Fatal("invalid tensor accepted")
	}
}

func TestWorldModelIntegration(t *testing.T) {
	modelDir := os.Getenv("TEST_WORLD_MODEL_DIR")
	runtimeDir := os.Getenv("TEST_YOLO_MODEL_DIR")
	photo := os.Getenv("TEST_WORLD_PHOTO")
	if modelDir == "" || runtimeDir == "" || photo == "" {
		t.Skip("set TEST_WORLD_MODEL_DIR, TEST_YOLO_MODEL_DIR and TEST_WORLD_PHOTO")
	}
	d, err := LoadWorldDetector(runtimeDir, modelDir, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	tokenizer, err := loadCLIPTokenizer(filepath.Join(modelDir, "vocab.json"), filepath.Join(modelDir, "merges.txt"))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := tokenizer.encode("a photo of a cat")
	if err != nil || !reflect.DeepEqual(tokens, []int64{49406, 320, 1125, 539, 320, 2368, 49407}) {
		t.Fatalf("CLIP tokens = %v, %v", tokens, err)
	}
	data, err := os.ReadFile(filepath.Clean(photo))
	if err != nil {
		t.Fatal(err)
	}
	labels, err := d.Detect(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("detected labels: %v", labels)
	input, err := yoloImageInput(data)
	if err != nil {
		t.Fatal(err)
	}
	imageTensor, err := ort.NewTensor(ort.NewShape(1, 3, 640, 640), input)
	if err != nil {
		t.Fatal(err)
	}
	defer imageTensor.Destroy()
	textTensor, err := ort.NewTensor(ort.NewShape(1, int64(len(d.categories)), 512), d.embeddings)
	if err != nil {
		t.Fatal(err)
	}
	defer textTensor.Destroy()
	outputs := make([]ort.Value, 1)
	if err := d.session.Run([]ort.Value{imageTensor, textTensor}, outputs); err != nil {
		t.Fatal(err)
	}
	defer outputs[0].Destroy()
	output := outputs[0].(*ort.Tensor[float32])
	anchors := int(output.GetShape()[2])
	for i, category := range d.categories {
		score := float32(0)
		for _, x := range output.GetData()[(i+4)*anchors : (i+5)*anchors] {
			score = max(score, x)
		}
		if score >= 0.1 {
			t.Logf("%s: %.3f", category, score)
		}
	}
	if len(labels) == 0 {
		t.Fatal("no labels detected in test photo")
	}
}
