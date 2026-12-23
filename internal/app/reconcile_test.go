package app

import (
	"context"
	"database/sql"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeTestJPEG(t *testing.T, path string, value uint8) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: value, A: 255})
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, nil); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReindexGalleryPaths(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server := &Server{db: db, config: Config{PhotoRoot: root, IndexWorkers: 1, ThumbnailMaxDimension: 64, ResizeFilter: "bilinear"}}
	server.templates, err = parseTemplates()
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(root, "old.jpg")
	writeTestJPEG(t, old, 50)
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	gallery, err := db.CreateGallery(ctx, "Test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddPhotosToGallery(ctx, gallery, []int64{1}); err != nil {
		t.Fatal(err)
	}
	check := func(path string, missing bool) {
		t.Helper()
		photos, err := db.PhotosForGallery(ctx, gallery)
		if err != nil || len(photos) != 1 || photos[0].Path != path || photos[0].Missing != missing {
			t.Fatalf("gallery = %+v, %v; want %s missing=%v", photos, err, path, missing)
		}
	}
	writeTestJPEG(t, old, 100)
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	check("old.jpg", false)
	moved := filepath.Join(root, "moved.jpg")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	check("moved.jpg", false)
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	check("moved.jpg", true)
	photos, err := db.PhotosForGallery(ctx, gallery)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	server.render(response, "collection", PageData{Page: "galleries", Collection: &Collection{ID: gallery, Name: "Test"}, Photos: photos, Selected: map[int64]bool{}})
	if !strings.Contains(response.Body.String(), "Unavailable: moved.jpg") {
		t.Fatalf("missing photo not shown: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `hx-delete="/gallery/?gallery_id=1&amp;ids=1"`) {
		t.Fatal("missing photo cannot be removed from its gallery")
	}
	response = httptest.NewRecorder()
	server.removeFromGallery(response, httptest.NewRequest(http.MethodDelete, "/gallery/?gallery_id=1&ids=1", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("remove missing photo: %d", response.Code)
	}
	if _, err := db.AddPhotosToGallery(ctx, gallery, []int64{1}); err != nil {
		t.Fatal(err)
	}
	writeTestJPEG(t, moved, 150)
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	check("moved.jpg", false)
}

func TestMissingPhotosExcludedFromLibraryAndRestored(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "incremental", true: "full"}[full], func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			deleted := filepath.Join(root, "deleted.jpg")
			writeTestJPEG(t, deleted, 50)
			writeTestJPEG(t, filepath.Join(root, "remaining.jpg"), 100)
			db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			server := &Server{db: db, config: Config{PhotoRoot: root, IndexWorkers: 1, ThumbnailMaxDimension: 64, ResizeFilter: "bilinear"}}
			if _, err := server.reindexPhotos(ctx); err != nil {
				t.Fatal(err)
			}
			var deletedID, remainingID int64
			if err := db.sql.QueryRowContext(ctx, `SELECT id FROM photos WHERE path = 'deleted.jpg'`).Scan(&deletedID); err != nil {
				t.Fatal(err)
			}
			if err := db.sql.QueryRowContext(ctx, `SELECT id FROM photos WHERE path = 'remaining.jpg'`).Scan(&remainingID); err != nil {
				t.Fatal(err)
			}
			gallery, err := db.CreateGallery(ctx, "Test")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.AddPhotosToGallery(ctx, gallery, []int64{deletedID}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.sql.ExecContext(ctx, `UPDATE photos SET taken_at = ?, day_of_year = 2,
				latitude = 51, longitude = 1, settlement = 'Deleted place', camera_model = 'Deleted camera'
				WHERE id = ?`, formatTime(time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)), deletedID); err != nil {
				t.Fatal(err)
			}
			var eventID int64
			if err := db.sql.QueryRowContext(ctx, `INSERT INTO events (auto_name, start_at, end_at) VALUES ('Test', ?, ?) RETURNING id`,
				formatTime(time.Now()), formatTime(time.Now())).Scan(&eventID); err != nil {
				t.Fatal(err)
			}
			if _, err := db.sql.ExecContext(ctx, `INSERT INTO event_photos (event_id, photo_id) VALUES (?, ?), (?, ?)`,
				eventID, deletedID, eventID, remainingID); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(deleted); err != nil {
				t.Fatal(err)
			}
			if full {
				_, err = server.reindexPhotos(ctx)
			} else {
				_, err = server.indexPhotos(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			photos, err := db.SearchPhotos(ctx, SearchData{})
			if err != nil || len(photos) != 1 || photos[0].ID != remainingID {
				t.Fatalf("search = %+v, %v", photos, err)
			}
			months, err := db.Months(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, month := range months {
				if month.Key == "2020-01" {
					t.Fatalf("deleted photo still counted in timeline: %+v", months)
				}
			}
			if photos, err := db.PhotosForMonth(ctx, "2020-01"); err != nil || len(photos) != 0 {
				t.Fatalf("timeline photos = %+v, %v", photos, err)
			}
			if points, err := db.MapPoints(ctx, 50, 52, 0, 2, 1, "", ""); err != nil || len(points) != 0 {
				t.Fatalf("map points = %+v, %v", points, err)
			}
			if models, err := db.CameraModels(ctx); err != nil || len(models) != 0 {
				t.Fatalf("camera filters = %v, %v", models, err)
			}
			if _, err := db.PhotoByID(ctx, deletedID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("missing photo lookup error = %v", err)
			}
			if id, err := db.RandomPhotoID(ctx); err != nil || id != remainingID {
				t.Fatalf("random photo = %d, %v", id, err)
			}
			event, err := db.EventByID(ctx, eventID)
			if err != nil || event.Count != 1 || event.CoverID != remainingID {
				t.Fatalf("event = %+v, %v", event, err)
			}
			galleryPhotos, err := db.PhotosForGallery(ctx, gallery)
			if err != nil || len(galleryPhotos) != 1 || !galleryPhotos[0].Missing {
				t.Fatalf("gallery = %+v, %v", galleryPhotos, err)
			}
			dlna, err := server.dlnaPhotosForContainer(ctx, "gallery/"+strconv.FormatInt(gallery, 10))
			if err != nil || len(dlna) != 0 {
				t.Fatalf("DLNA gallery = %+v, %v", dlna, err)
			}
			writeTestJPEG(t, deleted, 50)
			if _, err := server.indexPhotos(ctx); err != nil {
				t.Fatal(err)
			}
			galleryPhotos, err = db.PhotosForGallery(ctx, gallery)
			if err != nil || len(galleryPhotos) != 1 || galleryPhotos[0].Missing || galleryPhotos[0].ID != deletedID {
				t.Fatalf("restored gallery = %+v, %v", galleryPhotos, err)
			}
			photos, err = db.SearchPhotos(ctx, SearchData{})
			if err != nil || len(photos) != 2 {
				t.Fatalf("restored library = %+v, %v", photos, err)
			}
		})
	}
}

func TestReindexClearsObjectTags(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	paths := []string{filepath.Join(root, "first.jpg"), filepath.Join(root, "second.jpg")}
	past := time.Now().Add(-24 * time.Hour)
	for i, path := range paths {
		writeTestJPEG(t, path, uint8(50+i*50))
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server := &Server{db: db, detector: switchingDetector{}, config: Config{
		PhotoRoot: root, IndexWorkers: 1, ThumbnailMaxDimension: 64, ResizeFilter: "bilinear",
	}}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	var firstID, secondID int64
	if err := db.sql.QueryRowContext(ctx, `SELECT id FROM photos WHERE path = 'first.jpg'`).Scan(&firstID); err != nil {
		t.Fatal(err)
	}
	if err := db.sql.QueryRowContext(ctx, `SELECT id FROM photos WHERE path = 'second.jpg'`).Scan(&secondID); err != nil {
		t.Fatal(err)
	}
	setLabels := func(id int64) {
		t.Helper()
		if err := db.SetDetectedObjects(ctx, id, []string{"Old"}, "world:test"); err != nil {
			t.Fatal(err)
		}
	}
	checkLabels := func(id int64, want string) {
		t.Helper()
		photo, err := db.PhotoByID(ctx, id)
		if err != nil || (want == "" && len(photo.Objects) != 0) ||
			(want != "" && (len(photo.Objects) != 1 || photo.Objects[0] != want)) {
			t.Fatalf("photo %d labels = %v, %v; want %q", id, photo.Objects, err, want)
		}
	}
	setLabels(firstID)
	setLabels(secondID)
	if count, err := server.indexPhotos(ctx); err != nil || count != 0 {
		t.Fatalf("unchanged incremental index = %d, %v", count, err)
	}
	checkLabels(firstID, "Old")
	checkLabels(secondID, "Old")
	writeTestJPEG(t, paths[0], 150)
	if err := os.Chtimes(paths[0], past.Add(time.Hour), past.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if count, err := server.indexPhotos(ctx); err != nil || count != 1 {
		t.Fatalf("changed incremental index = %d, %v", count, err)
	}
	checkLabels(firstID, "")
	checkLabels(secondID, "Old")
	server.detectObjects(ctx)
	checkLabels(firstID, "Castle")
	checkLabels(secondID, "Old")
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	checkLabels(firstID, "")
	checkLabels(secondID, "")
	if count, err := db.PendingDetectionCount(ctx, "world:test"); err != nil || count != 2 {
		t.Fatalf("pending after full reindex = %d, %v", count, err)
	}
}

type switchingDetector struct{}

func (switchingDetector) DetectionID() string { return "world:test" }

func (switchingDetector) Detect(_ context.Context, data []byte) ([]string, error) {
	if data[0] == 2 {
		return nil, errors.New("inference failed")
	}
	return []string{"Castle"}, nil
}

func TestDetectionSwitchPreservesFailedPhotoLabels(t *testing.T) {
	ctx := context.Background()
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	for i, thumbnail := range [][]byte{{1}, {2}, nil} {
		path := strconv.Itoa(i) + ".jpg"
		if err := db.UpsertPhoto(ctx, PhotoRecord{Path: path, TakenAt: now, IndexedAt: now, Thumbnail: thumbnail, MediaType: "photo"}); err != nil {
			t.Fatal(err)
		}
		if err := db.SetDetectedObjects(ctx, int64(i+1), []string{"Bird"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	server := &Server{db: db, detector: switchingDetector{}}
	server.detectObjects(ctx)
	for id := int64(1); id <= 3; id++ {
		photo, err := db.PhotoByID(ctx, id)
		want := "Bird"
		if id == 1 {
			want = "Castle"
		}
		if err != nil || len(photo.Objects) != 1 || photo.Objects[0] != want {
			t.Fatalf("photo %d labels = %v, %v; want %s", id, photo.Objects, err, want)
		}
	}
	if count, err := db.PendingDetectionCount(ctx, "world:test"); err != nil || count != 2 {
		t.Fatalf("pending after failures = %d, %v", count, err)
	}
}

func TestWorldDetectionPipelineIntegration(t *testing.T) {
	runtimeDir, modelDir, photoPath := os.Getenv("TEST_YOLO_MODEL_DIR"), os.Getenv("TEST_WORLD_MODEL_DIR"), os.Getenv("TEST_WORLD_PHOTO")
	if runtimeDir == "" || modelDir == "" || photoPath == "" {
		t.Skip("set TEST_YOLO_MODEL_DIR, TEST_WORLD_MODEL_DIR and TEST_WORLD_PHOTO")
	}
	thumbnail, err := createThumbnail(photoPath, "bilinear", 416)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	server, err := NewServer(ctx, Config{
		DatabasePath: filepath.Join(t.TempDir(), "test.db"), PhotoRoot: t.TempDir(),
		ObjectModelDir: runtimeDir, WorldModelDir: modelDir, ObjectDetector: "yolo-world",
		ONNXIntraOpThreads: 2, ONNXInterOpThreads: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.stopDetection()
	db := server.db
	now := time.Now().UTC()
	if err := db.UpsertPhoto(ctx, PhotoRecord{Path: "photo.jpg", TakenAt: now, IndexedAt: now, MediaType: "photo", Thumbnail: thumbnail}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDetectedObjects(ctx, 1, []string{"Old label"}, ""); err != nil {
		t.Fatal(err)
	}
	server.detectObjects(ctx)
	photo, err := db.PhotoByID(ctx, 1)
	if err != nil || len(photo.Objects) == 0 || photo.Objects[0] == "Old label" {
		t.Fatalf("world labels = %v, %v", photo.Objects, err)
	}
	t.Logf("stored world labels: %v", photo.Objects)
	detector := server.detector.(interface{ DetectionID() string })
	if count, err := db.PendingDetectionCount(ctx, detector.DetectionID()); err != nil || count != 0 {
		t.Fatalf("pending after world detection = %d, %v", count, err)
	}
}

func TestRealDetectorSwitchIntegration(t *testing.T) {
	runtimeDir, modelDir, photoPath := os.Getenv("TEST_YOLO_MODEL_DIR"), os.Getenv("TEST_WORLD_MODEL_DIR"), os.Getenv("TEST_WORLD_PHOTO")
	if runtimeDir == "" || modelDir == "" || photoPath == "" {
		t.Skip("set TEST_YOLO_MODEL_DIR, TEST_WORLD_MODEL_DIR and TEST_WORLD_PHOTO")
	}
	thumbnail, err := createThumbnail(photoPath, "bilinear", 416)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	config := Config{
		DatabasePath: dbPath, PhotoRoot: t.TempDir(), ObjectModelDir: runtimeDir, WorldModelDir: modelDir,
		ONNXIntraOpThreads: 2, ONNXInterOpThreads: 1,
	}
	server, err := NewServer(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	server.stopDetection()
	now := time.Now().UTC()
	if err := server.db.UpsertPhoto(ctx, PhotoRecord{Path: "photo.jpg", TakenAt: now, IndexedAt: now, MediaType: "photo", Thumbnail: thumbnail}); err != nil {
		t.Fatal(err)
	}
	if err := server.db.SetDetectedObjects(ctx, 1, []string{"Old label"}, ""); err != nil {
		t.Fatal(err)
	}
	if changed, err := server.changeDetector(ctx, "yolo-world"); err != nil || !changed {
		t.Fatalf("switch to world = %v, %v", changed, err)
	}
	waitForDetection := func(s *Server, id string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			count, err := s.db.PendingDetectionCount(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if count == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("detection did not finish, pending = %d", count)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	worldID := server.detector.(interface{ DetectionID() string }).DetectionID()
	waitForDetection(server, worldID)
	photo, err := server.db.PhotoByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range photo.Objects {
		if label == "Old label" {
			t.Fatalf("world detection retained old label: %v", photo.Objects)
		}
	}
	server.Close()
	server, err = NewServer(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if server.detectorName != "yolo-world" {
		t.Fatalf("restart selected %q", server.detectorName)
	}
	if changed, err := server.changeDetector(ctx, "yolo11"); err != nil || !changed {
		t.Fatalf("switch to small = %v, %v", changed, err)
	}
	waitForDetection(server, "")
}

func TestReconcileHashCacheAndProgress(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "photo.jpg")
	writeTestJPEG(t, path, 50)
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{db: db, config: Config{PhotoRoot: root}}
	hashes, _, err := s.reconcilePhotoPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	original := hashes[path]
	progress := s.currentIndexProgress()
	if progress.Message != "Reconciling file paths" || progress.Processed != 0 || progress.Total != 0 {
		t.Fatalf("reconciliation progress = %+v", progress)
	}
	if _, err := db.sql.ExecContext(ctx, `UPDATE file_hash_cache SET hash = 'cached' WHERE path = 'photo.jpg'`); err != nil {
		t.Fatal(err)
	}
	hashes, _, err = s.reconcilePhotoPaths(ctx)
	if err != nil || hashes[path] != "cached" {
		t.Fatalf("cached hash = %q, error %v", hashes[path], err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	changedTime := info.ModTime().Add(time.Second)
	if err := os.Chtimes(path, changedTime, changedTime); err != nil {
		t.Fatal(err)
	}
	hashes, _, err = s.reconcilePhotoPaths(ctx)
	if err != nil || hashes[path] != original {
		t.Fatalf("recomputed hash = %q, want %q; error %v", hashes[path], original, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.reconcilePhotoPaths(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan returned %v", err)
	}
}

func TestReconcileResumesAfterScanFailure(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	first := filepath.Join(root, "a.jpg")
	writeTestJPEG(t, first, 50)
	broken := filepath.Join(root, "z.jpg")
	if err := os.Symlink("missing.jpg", broken); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{db: db, config: Config{PhotoRoot: root}}
	if _, _, err := s.reconcilePhotoPaths(ctx); err == nil {
		t.Fatal("expected broken link to stop the scan")
	}
	var hash string
	if err := db.sql.QueryRowContext(ctx, `SELECT hash FROM file_hash_cache WHERE path = 'a.jpg'`).Scan(&hash); err != nil || hash == "" {
		t.Fatalf("completed hash was not retained: %q, %v", hash, err)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	hashes, _, err := s.reconcilePhotoPaths(ctx)
	if err != nil || hashes[first] != hash {
		t.Fatalf("resumed scan hash = %q, want %q; error %v", hashes[first], hash, err)
	}
}

func TestReindexAmbiguousCopiesRemainMissing(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server := &Server{db: db, config: Config{PhotoRoot: root, IndexWorkers: 1, ThumbnailMaxDimension: 64, ResizeFilter: "bilinear"}}
	old := filepath.Join(root, "old.jpg")
	writeTestJPEG(t, old, 80)
	data, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	gallery, err := db.CreateGallery(ctx, "Test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddPhotosToGallery(ctx, gallery, []int64{1}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"copy1.jpg", "copy2.jpg"} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	photos, err := db.PhotosForGallery(ctx, gallery)
	if err != nil || len(photos) != 1 || photos[0].Path != "old.jpg" || !photos[0].Missing {
		t.Fatalf("ambiguous gallery = %+v, %v", photos, err)
	}
}

func TestIncrementalIndexDetectsMovedOldFile(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server := &Server{db: db, config: Config{PhotoRoot: root, IndexWorkers: 1, ThumbnailMaxDimension: 64, ResizeFilter: "bilinear"}}
	old := filepath.Join(root, "old.jpg")
	writeTestJPEG(t, old, 60)
	past := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	gallery, err := db.CreateGallery(ctx, "Test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddPhotosToGallery(ctx, gallery, []int64{1}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, filepath.Join(root, "new.jpg")); err != nil {
		t.Fatal(err)
	}
	if count, err := server.indexPhotos(ctx); err != nil || count != 1 {
		t.Fatalf("incremental indexing = %d, %v", count, err)
	}
	photos, err := db.PhotosForGallery(ctx, gallery)
	if err != nil || len(photos) != 1 || photos[0].Path != "new.jpg" || photos[0].Missing {
		t.Fatalf("moved gallery = %+v, %v", photos, err)
	}
	oldHash, err := contentHash(ctx, filepath.Join(root, "new.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	writeTestJPEG(t, filepath.Join(root, "new.jpg"), 120)
	if err := os.Chtimes(filepath.Join(root, "new.jpg"), past, past); err != nil {
		t.Fatal(err)
	}
	if count, err := server.indexPhotos(ctx); err != nil || count != 1 {
		t.Fatalf("edited file indexing = %d, %v", count, err)
	}
	var newHash string
	if err := db.sql.QueryRowContext(ctx, `SELECT content_hash FROM photos WHERE path = 'new.jpg'`).Scan(&newHash); err != nil {
		t.Fatal(err)
	}
	if newHash == oldHash {
		t.Fatal("edited file hash was not updated")
	}
}

func TestMigrateGalleryPathsPreservesMembership(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	root := t.TempDir()
	writeTestJPEG(t, filepath.Join(root, "legacy.jpg"), 50)
	writeTestJPEG(t, filepath.Join(root, "other.jpg"), 200)
	db, err := OpenDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`INSERT INTO photos (id, path, taken_at) VALUES
			(10, 'legacy.jpg', '2020-01-01 00:00:00.000000'),
			(11, 'other.jpg', '2020-01-02 00:00:00.000000');
		INSERT INTO collections (id, name, description) VALUES
			(20, 'Legacy', 'Existing gallery'), (21, 'Shared', 'Second gallery'), (22, 'Empty', '');
		DROP TABLE collection_photos;
		ALTER TABLE photos DROP COLUMN content_hash;
		ALTER TABLE photos DROP COLUMN missing;
		CREATE TABLE collection_photos (collection_id INTEGER NOT NULL REFERENCES collections(id) ON DELETE CASCADE, photo_id INTEGER NOT NULL REFERENCES photos(id) ON DELETE CASCADE, PRIMARY KEY (collection_id, photo_id));
		INSERT INTO collection_photos VALUES (20, 10), (20, 11), (21, 10), (0, 10);`)
	if err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db != nil {
			db.Close()
		}
	}()
	check := func(firstPath string) {
		t.Helper()
		for _, tt := range []struct {
			id          int64
			name        string
			description string
			want        map[int64]string
		}{
			{0, "selected", "", map[int64]string{10: firstPath}},
			{20, "Legacy", "Existing gallery", map[int64]string{10: firstPath, 11: "other.jpg"}},
			{21, "Shared", "Second gallery", map[int64]string{10: firstPath}},
			{22, "Empty", "", map[int64]string{}},
		} {
			gallery, err := db.CollectionByID(ctx, tt.id)
			if err != nil || gallery.Name != tt.name || gallery.Description != tt.description || gallery.Count != len(tt.want) {
				t.Fatalf("gallery %d metadata = %+v, %v", tt.id, gallery, err)
			}
			photos, err := db.PhotosForGallery(ctx, tt.id)
			if err != nil || len(photos) != len(tt.want) {
				t.Fatalf("gallery %d photos = %+v, %v", tt.id, photos, err)
			}
			for _, photo := range photos {
				if path, ok := tt.want[photo.ID]; !ok || path != photo.Path || photo.Missing {
					t.Errorf("gallery %d unexpected photo = %+v", tt.id, photo)
				}
			}
		}
	}
	check("legacy.jpg")

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	check("legacy.jpg")

	server := &Server{db: db, config: Config{PhotoRoot: root, IndexWorkers: 1, ThumbnailMaxDimension: 64, ResizeFilter: "bilinear"}}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	check("legacy.jpg")
	if err := os.Rename(filepath.Join(root, "legacy.jpg"), filepath.Join(root, "moved.jpg")); err != nil {
		t.Fatal(err)
	}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	check("moved.jpg")

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	check("moved.jpg")
}
