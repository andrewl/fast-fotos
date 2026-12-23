package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewl/fast-fotos/internal/faces"
)

func testFace(vector ...float32) faces.Face {
	return faces.Face{Bounds: image.Rect(10, 10, 40, 40), Embedding: vector, Crop: []byte("face")}
}

func TestFaceCollectionsAndCorrections(t *testing.T) {
	ctx := context.Background()
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	for i := 1; i <= 2; i++ {
		if err := db.UpsertPhoto(ctx, PhotoRecord{Path: fmt.Sprintf("%d.jpg", i), ContentHash: fmt.Sprintf("hash%d", i),
			TakenAt: now.Add(time.Duration(i) * time.Hour), IndexedAt: now, MediaType: "photo"}); err != nil {
			t.Fatal(err)
		}
	}
	gallery, err := db.CreateGallery(ctx, "My gallery")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddPhotosToGallery(ctx, gallery, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := db.saveFaces(ctx, pendingFacePhoto{ID: 1, Path: "1.jpg", Hash: "hash1"}, "model", []faces.Face{testFace(1, 0)}); err != nil {
		t.Fatal(err)
	}
	second := testFace(0, 1)
	second.Bounds = image.Rect(50, 10, 80, 40)
	if err := db.saveFaces(ctx, pendingFacePhoto{ID: 2, Path: "2.jpg", Hash: "hash2"}, "model", []faces.Face{testFace(.99, .01), second}); err != nil {
		t.Fatal(err)
	}
	people, err := db.facePeople(ctx)
	if err != nil || len(people) != 2 {
		t.Fatalf("people = %+v, %v", people, err)
	}
	var person, other FacePerson
	for _, p := range people {
		if p.Count == 2 {
			person = p
		} else {
			other = p
		}
	}
	if person.ID == 0 || other.ID == 0 {
		t.Fatalf("incorrect grouping: %+v", people)
	}
	detections, err := db.facePersonDetections(ctx, person.ID)
	if err != nil || len(detections) != 2 || detections[0].PhotoID != 2 || person.CoverID != detections[0].ID {
		t.Fatalf("latest face cover = %+v detections=%+v err=%v", person, detections, err)
	}
	photos, err := db.facePersonPhotos(ctx, person.ID)
	if err != nil || len(photos) != 2 || photos[0].ID != 1 || photos[1].ID != 2 {
		t.Fatalf("face collection photos = %+v, %v", photos, err)
	}
	galleries, err := db.Collections(ctx)
	if err != nil || len(galleries) != 2 {
		t.Fatalf("face collections leaked into galleries: %+v, %v", galleries, err)
	}
	if err := db.DeleteCollection(ctx, person.ID); !errors.Is(err, errFaceCollection) {
		t.Fatalf("face collection deletion = %v", err)
	}
	if _, err := db.AddPhotosToGallery(ctx, person.ID, []int64{1}); !errors.Is(err, errFaceCollection) {
		t.Fatalf("face collection mutation = %v", err)
	}
	if err := db.renameFacePerson(ctx, person.ID, "Alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.ExecContext(ctx, `UPDATE photos SET missing = 1 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	visible, err := db.facePeople(ctx)
	if err != nil || len(visible) != 1 || visible[0].ID != person.ID || visible[0].CoverID != detections[1].ID || visible[0].Count != 1 {
		t.Fatalf("missing photo did not update face cover: %+v, %v", visible, err)
	}
	if _, err := db.sql.ExecContext(ctx, `UPDATE photos SET missing = 0 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	// A full index of unchanged content must not destroy names or assignments.
	if err := db.UpsertPhoto(ctx, PhotoRecord{Path: "2.jpg", ContentHash: "hash2", TakenAt: now.Add(2 * time.Hour), IndexedAt: now, MediaType: "photo"}); err != nil {
		t.Fatal(err)
	}
	if count, err := db.pendingFaceCount(ctx, "model"); err != nil || count != 0 {
		t.Fatalf("unchanged reindex pending = %d, %v", count, err)
	}
	if err := db.UpsertPhoto(ctx, PhotoRecord{Path: "2.jpg", ContentHash: "changed", TakenAt: now.Add(2 * time.Hour), IndexedAt: now, MediaType: "photo"}); err != nil {
		t.Fatal(err)
	}
	if count, err := db.pendingFaceCount(ctx, "model"); err != nil || count != 1 {
		t.Fatalf("changed image pending = %d, %v", count, err)
	}
	if err := db.saveFaces(ctx, pendingFacePhoto{ID: 2, Path: "2.jpg", Hash: "changed"}, "model", []faces.Face{testFace(.99, .01), second}); err != nil {
		t.Fatal(err)
	}
	named, err := db.facePerson(ctx, person.ID)
	if err != nil || named.Name != "Alice" {
		t.Fatalf("name not preserved: %+v, %v", named, err)
	}
	if err := db.saveFaces(ctx, pendingFacePhoto{ID: 2, Path: "2.jpg", Hash: "changed"}, "model", []faces.Face{testFace(0, 0)}); err == nil {
		t.Fatal("invalid embedding accepted")
	}
	if photos, err := db.facePersonPhotos(ctx, person.ID); err != nil || len(photos) != 2 {
		t.Fatalf("failed rescan destroyed face assignments: %+v, %v", photos, err)
	}
	if _, err := db.sql.ExecContext(ctx, `UPDATE photos SET path = 'moved.jpg' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if photos, err := db.facePersonPhotos(ctx, person.ID); err != nil || len(photos) != 2 || photos[1].Path != "moved.jpg" {
		t.Fatalf("face collection did not follow moved photo: %+v, %v", photos, err)
	}
	if err := db.mergeFacePeople(ctx, other.ID, person.ID); err != nil {
		t.Fatal(err)
	}
	detections, err = db.facePersonDetections(ctx, person.ID)
	if err != nil || len(detections) != 3 {
		t.Fatalf("merged detections = %+v, %v", detections, err)
	}
	if err := db.moveFace(ctx, person.ID, detections[0].ID, 0); err != nil {
		t.Fatal(err)
	}
	photos, err = db.facePersonPhotos(ctx, person.ID)
	if err != nil || len(photos) != 2 {
		t.Fatalf("moving one of two faces removed photo: %+v, %v", photos, err)
	}
	if err := db.removeFace(ctx, person.ID, detections[1].ID); err != nil {
		t.Fatal(err)
	}
	photos, err = db.facePersonPhotos(ctx, person.ID)
	if err != nil || len(photos) != 1 || photos[0].ID != 1 {
		t.Fatalf("removing final face did not update membership: %+v, %v", photos, err)
	}
	if err := db.setFaceEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := db.clearFaces(ctx); err != nil {
		t.Fatal(err)
	}
	if enabled, err := db.faceEnabled(ctx); err != nil || enabled {
		t.Fatalf("clear did not disable detection: %v, %v", enabled, err)
	}
	if people, err := db.facePeople(ctx); err != nil || len(people) != 0 {
		t.Fatalf("clear left faces: %+v, %v", people, err)
	}
	if photos, err := db.PhotosForGallery(ctx, gallery); err != nil || len(photos) != 2 {
		t.Fatalf("clear affected gallery: %+v, %v", photos, err)
	}
}

type fakeFaceDetector struct{}

func (fakeFaceDetector) Detect(context.Context, []byte) ([]faces.Face, error) {
	return []faces.Face{testFace(1, 0)}, nil
}
func (fakeFaceDetector) Close() error    { return nil }
func (fakeFaceDetector) ModelID() string { return "test-model" }

func TestFaceDetectionAndRoutes(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "photo.jpg")
	writeTestJPEG(t, path, 100)
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	if err := db.UpsertPhoto(ctx, PhotoRecord{Path: "photo.jpg", ContentHash: "hash", TakenAt: now, IndexedAt: now, MediaType: "photo"}); err != nil {
		t.Fatal(err)
	}
	server := &Server{db: db, config: Config{PhotoRoot: root}, faceLoader: func() (faces.Detector, error) { return fakeFaceDetector{}, nil }}
	t.Cleanup(server.Close)
	server.templates, err = parseTemplates()
	if err != nil {
		t.Fatal(err)
	}
	if enabled, err := db.faceEnabled(ctx); err != nil || enabled {
		t.Fatalf("default face setting = %v, %v", enabled, err)
	}
	if err := server.changeFaceDetection(ctx, "enable"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		count, err := db.pendingFaceCount(ctx, "test-model")
		if err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("face detection did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	people, err := db.facePeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("detected people = %+v, %v", people, err)
	}
	routes := server.Routes()
	for _, path := range []string{
		"/faces", fmt.Sprintf("/faces/%d", people[0].ID),
		fmt.Sprintf("/faces/%d/photo/1", people[0].ID),
		fmt.Sprintf("/face-crops/%d", people[0].CoverID),
	} {
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", path, response.Code, response.Body.String())
		}
	}
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/faces/%d", people[0].ID), nil))
	if !strings.Contains(response.Body.String(), fmt.Sprintf("/faces/%d/photo/1", people[0].ID)) ||
		!strings.Contains(response.Body.String(), "Review detected faces") ||
		!strings.Contains(response.Body.String(), fmt.Sprintf("/galleries/%d/download", people[0].ID)) {
		t.Fatalf("face collection missing photo navigation: %s", response.Body.String())
	}
	response = httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/galleries/%d/download?raw=false", people[0].ID), nil))
	if response.Code != http.StatusOK {
		t.Fatalf("face collection download = %d %s", response.Code, response.Body.String())
	}
	request := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/faces/%d/name", people[0].ID), strings.NewReader("name=Alice"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response = httptest.NewRecorder()
	routes.ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("rename = %d %s", response.Code, response.Body.String())
	}
	response = httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/faces/%d/photo/1", people[0].ID), nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Alice") {
		t.Fatalf("photo lost face collection context: %d %s", response.Code, response.Body.String())
	}
	if err := server.changeFaceDetection(ctx, "disable"); err != nil {
		t.Fatal(err)
	}
	if enabled, err := db.faceEnabled(ctx); err != nil || enabled {
		t.Fatalf("disable setting = %v, %v", enabled, err)
	}
	if people, err := db.facePeople(ctx); err != nil || len(people) != 1 {
		t.Fatalf("disable removed faces: %+v, %v", people, err)
	}
	server.faceLoader = func() (faces.Detector, error) { return nil, errors.New("missing model") }
	if err := server.changeFaceDetection(ctx, "enable"); err == nil {
		t.Fatal("missing models accepted")
	}
	if enabled, err := db.faceEnabled(ctx); err != nil || enabled {
		t.Fatalf("failed enable changed setting = %v, %v", enabled, err)
	}
	if people, err := db.facePeople(ctx); err != nil || len(people) != 1 {
		t.Fatalf("failed enable altered faces: %+v, %v", people, err)
	}
}

func TestFaceModelsMissingOnRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := OpenDB(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := db.setFaceEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(ctx, Config{DatabasePath: dbPath, PhotoRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if !server.faceEnabled || server.faceDetector != nil || server.faceLoadError == "" {
		t.Fatalf("missing models did not leave the app usable: enabled=%v detector=%v error=%q",
			server.faceEnabled, server.faceDetector, server.faceLoadError)
	}
	if err := server.changeFaceDetection(ctx, "disable"); err != nil {
		t.Fatal(err)
	}
}

func TestFaceIdentitySurvivesReindexAndMove(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "first.jpg")
	writeTestJPEG(t, path, 100)
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	server := &Server{db: db, faceDetector: fakeFaceDetector{}, config: Config{
		PhotoRoot: root, IndexWorkers: 1, ThumbnailMaxDimension: 64, ResizeFilter: "bilinear",
	}}
	defer server.Close()
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	server.detectFaces(ctx)
	people, err := db.facePeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("initial faces = %+v, %v", people, err)
	}
	id := people[0].ID
	if err := db.renameFacePerson(ctx, id, "Alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	if count, err := db.pendingFaceCount(ctx, "test-model"); err != nil || count != 0 {
		t.Fatalf("unchanged full reindex queued %d photos: %v", count, err)
	}
	if err := os.Rename(path, filepath.Join(root, "moved.jpg")); err != nil {
		t.Fatal(err)
	}
	if _, err := server.reindexPhotos(ctx); err != nil {
		t.Fatal(err)
	}
	people, err = db.facePeople(ctx)
	if err != nil || len(people) != 1 || people[0].ID != id || people[0].Name != "Alice" {
		t.Fatalf("face identity lost after move: %+v, %v", people, err)
	}
	photos, err := db.facePersonPhotos(ctx, id)
	if err != nil || len(photos) != 1 || photos[0].Path != "moved.jpg" {
		t.Fatalf("face collection lost moved photo: %+v, %v", photos, err)
	}
}

func TestFaceModelUpgradePreservesAssignedPerson(t *testing.T) {
	ctx := context.Background()
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	if err := db.UpsertPhoto(ctx, PhotoRecord{Path: "photo.jpg", ContentHash: "unchanged", TakenAt: now, IndexedAt: now, MediaType: "photo"}); err != nil {
		t.Fatal(err)
	}
	photo := pendingFacePhoto{ID: 1, Path: "photo.jpg", Hash: "unchanged"}
	if err := db.saveFaces(ctx, photo, "model-a", []faces.Face{testFace(1, 0)}); err != nil {
		t.Fatal(err)
	}
	people, err := db.facePeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("people = %v, %v", people, err)
	}
	if err := db.renameFacePerson(ctx, people[0].ID, "Alice"); err != nil {
		t.Fatal(err)
	}
	if err := db.saveFaces(ctx, photo, "model-b", []faces.Face{testFace(0, 1)}); err != nil {
		t.Fatal(err)
	}
	after, err := db.facePeople(ctx)
	if err != nil || len(after) != 1 || after[0].ID != people[0].ID || after[0].Name != "Alice" {
		t.Fatalf("model upgrade lost identity: %+v, %v", after, err)
	}
}

func TestRealFaceProcessingIntegration(t *testing.T) {
	runtime, model, input := os.Getenv("TEST_FACE_RUNTIME_DIR"), os.Getenv("TEST_FACE_MODEL_DIR"), os.Getenv("TEST_FACE_PHOTO")
	if runtime == "" || model == "" || input == "" {
		t.Skip("set TEST_FACE_RUNTIME_DIR, TEST_FACE_MODEL_DIR and TEST_FACE_PHOTO")
	}
	data, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	config := Config{DatabasePath: dbPath, PhotoRoot: root, ObjectModelDir: runtime,
		FaceModelDir: model, ONNXIntraOpThreads: 2, ONNXInterOpThreads: 1}
	server, err := NewServer(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	server.stopDetection()
	now := time.Now().UTC()
	for i := 1; i <= 2; i++ {
		name := fmt.Sprintf("%d.jpg", i)
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := server.db.UpsertPhoto(ctx, PhotoRecord{Path: name, ContentHash: name, TakenAt: now.Add(time.Duration(i) * time.Hour),
			IndexedAt: now, Thumbnail: data, MediaType: "photo"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := server.changeFaceDetection(ctx, "enable"); err != nil {
		t.Fatal(err)
	}
	modelID := server.faceDetector.ModelID()
	deadline := time.Now().Add(60 * time.Second)
	for {
		pending, err := server.db.pendingFaceCount(ctx, modelID)
		if err != nil {
			t.Fatal(err)
		}
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("face processing did not finish: %d pending", pending)
		}
		time.Sleep(20 * time.Millisecond)
	}
	people, err := server.db.facePeople(ctx)
	if err != nil || len(people) != 1 || people[0].Count != 2 {
		t.Fatalf("real face grouping = %+v, %v", people, err)
	}
	id := people[0].ID
	if err := server.db.renameFacePerson(ctx, id, "Alice"); err != nil {
		t.Fatal(err)
	}
	server.Close()
	server, err = NewServer(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	person, err := server.db.facePerson(ctx, id)
	if err != nil || person.Name != "Alice" || !server.faceEnabled || server.faceDetector == nil {
		t.Fatalf("face data not restored: %+v enabled=%v err=%v", person, server.faceEnabled, err)
	}
	routes := server.Routes()
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/faces/%d", id), nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Alice") ||
		!strings.Contains(response.Body.String(), fmt.Sprintf("/faces/%d/photo/2", id)) {
		t.Fatalf("face collection = %d %s", response.Code, response.Body.String())
	}
}

type blockingFaceDetector struct {
	started chan struct{}
	closed  chan struct{}
}

func (d *blockingFaceDetector) Detect(ctx context.Context, _ []byte) ([]faces.Face, error) {
	close(d.started)
	<-ctx.Done()
	return []faces.Face{testFace(1, 0)}, nil
}
func (d *blockingFaceDetector) Close() error    { close(d.closed); return nil }
func (d *blockingFaceDetector) ModelID() string { return "blocking" }

func TestClearFacesCancelsRunningDetection(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeTestJPEG(t, filepath.Join(root, "photo.jpg"), 100)
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := db.UpsertPhoto(ctx, PhotoRecord{Path: "photo.jpg", ContentHash: "hash", TakenAt: now, IndexedAt: now, MediaType: "photo"}); err != nil {
		t.Fatal(err)
	}
	detector := &blockingFaceDetector{started: make(chan struct{}), closed: make(chan struct{})}
	server := &Server{db: db, config: Config{PhotoRoot: root}, faceLoader: func() (faces.Detector, error) { return detector, nil }}
	t.Cleanup(server.Close)
	if err := server.changeFaceDetection(ctx, "enable"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-detector.started:
	case <-time.After(5 * time.Second):
		t.Fatal("detection did not start")
	}
	if err := server.changeFaceDetection(ctx, "clear"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-detector.closed:
	default:
		t.Fatal("detector was not closed")
	}
	if people, err := db.facePeople(ctx); err != nil || len(people) != 0 {
		t.Fatalf("in-flight detection wrote after clear: %+v, %v", people, err)
	}
}
