package app

import (
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Config holds configuration parameters for running the application.
type Config struct {
	DatabasePath          string
	PhotoRoot             string
	ListenAddress         string
	LogLevel              slog.Level
	IndexWorkers          int
	ThumbnailMaxDimension int
	ResizeFilter          string
	InstanceName          string
	GeoNamesDir           string
	ObjectModelDir        string
	ObjectDetector        string
	WorldModelDir         string
	FaceModelDir          string
	// ONNX thread counts; 0 uses the ONNX Runtime default.
	ONNXIntraOpThreads int
	ONNXInterOpThreads int
}

// ConfigFromEnvironment loads and validates application configuration settings from environment variables.
func ConfigFromEnvironment() (Config, error) {
	return ConfigFromArgs(nil)
}

// ConfigFromArgs loads configuration from environment variables and command-line arguments
// (excluding the program name): [-name NAME] [PHOTO_DIR]. PHOTO_ROOT takes precedence over
// the PHOTO_DIR argument, and -name takes precedence over INSTANCE_NAME.
func ConfigFromArgs(args []string) (Config, error) {
	flags := flag.NewFlagSet("fast-fotos", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	instanceName := flags.String("name", "", "instance `name` shown after the application name and in the DLNA name")
	flags.StringVar(instanceName, "n", "", "shorthand for -name")
	if err := flags.Parse(args); err != nil {
		return Config{}, errors.New("usage: fast-fotos [-name NAME] [PHOTO_DIR]: " + err.Error())
	}
	if flags.NArg() > 1 {
		return Config{}, errors.New("usage: fast-fotos [-name NAME] [PHOTO_DIR]")
	}
	config := Config{
		InstanceName:          strings.TrimSpace(os.Getenv("INSTANCE_NAME")),
		DatabasePath:          os.Getenv("DATABASE_PATH"),
		PhotoRoot:             os.Getenv("PHOTO_ROOT"),
		ListenAddress:         os.Getenv("LISTEN_ADDR"),
		LogLevel:              slog.LevelInfo,
		IndexWorkers:          defaultIndexWorkers(),
		ThumbnailMaxDimension: defaultThumbnailMaxDimension,
		ResizeFilter:          "bilinear",
		GeoNamesDir:           os.Getenv("GEONAMES_DIR"),
		ObjectModelDir:        os.Getenv("OBJECT_MODEL_DIR"),
		ObjectDetector:        strings.ToLower(strings.TrimSpace(os.Getenv("OBJECT_DETECTOR"))),
		WorldModelDir:         os.Getenv("YOLO_WORLD_MODEL_DIR"),
		FaceModelDir:          os.Getenv("FACE_MODEL_DIR"),
	}
	if config.ObjectDetector == "" {
		config.ObjectDetector = "yolo11"
	}
	if config.WorldModelDir == "" {
		config.WorldModelDir = "./yolo-world-model"
	}
	if config.FaceModelDir == "" {
		config.FaceModelDir = "./face-models"
	}
	if config.ObjectDetector != "yolo11" && config.ObjectDetector != "yolo-world" {
		return Config{}, errors.New("OBJECT_DETECTOR must be yolo11 or yolo-world")
	}
	if config.ObjectDetector == "yolo-world" && config.ObjectModelDir == "" {
		return Config{}, errors.New("yolo-world requires OBJECT_MODEL_DIR")
	}
	if *instanceName != "" {
		config.InstanceName = strings.TrimSpace(*instanceName)
	}
	if len([]rune(config.InstanceName)) > 100 {
		return Config{}, errors.New("instance name must be at most 100 characters")
	}
	if config.PhotoRoot == "" && flags.NArg() == 1 {
		config.PhotoRoot = flags.Arg(0)
	}
	if config.DatabasePath == "" {
		config.DatabasePath = "fast-fotos.db"
	}
	if config.PhotoRoot == "" {
		return Config{}, errors.New("PHOTO_ROOT or a photo directory argument is required")
	}
	if config.ListenAddress == "" {
		config.ListenAddress = ":8090"
	}
	if value := os.Getenv("LOG_LEVEL"); value != "" {
		switch strings.ToLower(value) {
		case "debug":
			config.LogLevel = slog.LevelDebug
		case "info":
			config.LogLevel = slog.LevelInfo
		case "warn":
			config.LogLevel = slog.LevelWarn
		case "error":
			config.LogLevel = slog.LevelError
		default:
			return Config{}, errors.New("LOG_LEVEL must be debug, info, warn, or error")
		}
	}
	if value := os.Getenv("INDEX_WORKER"); value != "" {
		workers, err := strconv.Atoi(value)
		if err != nil || workers < 1 {
			return Config{}, errors.New("INDEX_WORKER must be a positive integer")
		}
		config.IndexWorkers = workers
	}
	if value := os.Getenv("THUMBNAIL_MAX_DIMENSION"); value != "" {
		dimension, err := strconv.Atoi(value)
		if err != nil || dimension < 1 {
			return Config{}, errors.New("THUMBNAIL_MAX_DIMENSION must be a positive integer")
		}
		config.ThumbnailMaxDimension = dimension
	}
	if value := os.Getenv("RESIZE_FILTER"); value != "" {
		config.ResizeFilter = strings.ToLower(value)
	}
	if config.ResizeFilter != "bilinear" && config.ResizeFilter != "approx-bilinear" && config.ResizeFilter != "catmull-rom" {
		return Config{}, errors.New("RESIZE_FILTER must be bilinear, approx-bilinear, or catmull-rom")
	}
	var err error
	if config.ONNXIntraOpThreads, err = threadsFromEnvironment("ONNX_INTRA_OP_THREADS"); err != nil {
		return Config{}, err
	}
	if config.ONNXInterOpThreads, err = threadsFromEnvironment("ONNX_INTER_OP_THREADS"); err != nil {
		return Config{}, err
	}
	return config, nil
}

// threadsFromEnvironment reads a non-negative thread count; unset means 0 (ONNX Runtime default).
func threadsFromEnvironment(name string) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return 0, nil
	}
	threads, err := strconv.Atoi(value)
	if err != nil || threads < 0 {
		return 0, errors.New(name + " must be a non-negative integer")
	}
	return threads, nil
}

// defaultIndexWorkers calculates the default number of concurrent indexing worker goroutines.
func defaultIndexWorkers() int {
	return min(4, max(1, runtime.GOMAXPROCS(0)))
}
