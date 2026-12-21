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
