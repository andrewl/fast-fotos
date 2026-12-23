// Package onnxruntime coordinates the process-wide ONNX Runtime environment.
package onnxruntime

import (
	"fmt"
	"path/filepath"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

var mu sync.Mutex

func Initialize(directory string) error {
	mu.Lock()
	defer mu.Unlock()
	if ort.IsInitialized() {
		return nil
	}
	paths, err := filepath.Glob(filepath.Join(directory, "libonnxruntime.so.*"))
	if err != nil {
		return fmt.Errorf("find ONNX Runtime library in %s: %w", directory, err)
	}
	if len(paths) == 0 {
		return fmt.Errorf("ONNX Runtime library is missing from %s", directory)
	}
	ort.SetSharedLibraryPath(paths[0])
	if err := ort.InitializeEnvironment(ort.WithLogLevelError()); err != nil {
		return fmt.Errorf("initialize ONNX Runtime: %w", err)
	}
	return nil
}
