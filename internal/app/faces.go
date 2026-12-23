package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/andrewl/fast-fotos/internal/faces"
)

func (s *Server) loadFaceDetector() (faces.Detector, error) {
	if s.faceLoader != nil {
		return s.faceLoader()
	}
	if s.config.ObjectModelDir == "" {
		return nil, errors.New("set OBJECT_MODEL_DIR to the ONNX Runtime directory")
	}
	modelDir := s.config.FaceModelDir
	if modelDir == "" {
		modelDir = "./face-models"
	}
	detector, err := faces.Load(s.config.ObjectModelDir, modelDir, s.config.ONNXIntraOpThreads, s.config.ONNXInterOpThreads)
	if err != nil {
		return nil, err
	}
	return detector, nil
}

func (s *Server) changeFaceDetection(ctx context.Context, action string) error {
	if action != "enable" && action != "disable" && action != "clear" {
		return errors.New("invalid face detection action")
	}
	s.modelMu.Lock()
	s.detectMu.Lock()
	closing := s.closing
	s.detectMu.Unlock()
	if closing {
		s.modelMu.Unlock()
		return errors.New("the server is closing")
	}
	if action == "enable" && s.faceEnabled && s.faceDetector != nil {
		s.modelMu.Unlock()
		return nil
	}
	var detector faces.Detector
	var err error
	s.stopDetection()
	if action == "enable" {
		detector, err = s.loadFaceDetector()
		if err != nil {
			s.modelMu.Unlock()
			s.startDetection()
			return fmt.Errorf("could not load face models: %w", err)
		}
	}
	if action == "clear" {
		err = s.db.clearFaces(ctx)
	} else {
		err = s.db.setFaceEnabled(ctx, action == "enable")
	}
	if err != nil {
		if detector != nil {
			_ = detector.Close()
		}
		s.modelMu.Unlock()
		s.startDetection()
		return fmt.Errorf("could not save face settings: %w", err)
	}
	old := s.faceDetector
	s.faceDetector = detector
	s.faceEnabled = action == "enable"
	s.faceLoadError = ""
	if old != nil {
		_ = old.Close()
	}
	s.modelMu.Unlock()
	s.startDetection()
	return nil
}

func (s *Server) setFaceDetection(w http.ResponseWriter, r *http.Request) {
	action := r.FormValue("action")
	if action != "enable" && action != "disable" && action != "clear" {
		s.renderMaintenance(w, r, http.StatusBadRequest, "", "Invalid face detection action.")
		return
	}
	if err := s.changeFaceDetection(r.Context(), action); err != nil {
		slog.Warn("could not change face detection", "error", err)
		s.renderMaintenance(w, r, http.StatusInternalServerError, "", err.Error())
		return
	}
	http.Redirect(w, r, "/maintenance", http.StatusSeeOther)
}

const (
	maxFaceFileBytes = 128 << 20
	maxFacePixels    = 60_000_000
)

func (s *Server) facePhotoData(ctx context.Context, photo pendingFacePhoto) ([]byte, error) {
	f, err := os.Open(filepath.Join(s.config.PhotoRoot, photo.Path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, err
	}
	cfg, _, decodeErr := image.DecodeConfig(f)
	if decodeErr == nil && cfg.Width > 0 && cfg.Height > 0 &&
		int64(cfg.Width) <= maxFacePixels/int64(cfg.Height) && before.Size() <= maxFaceFileBytes {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, maxFaceFileBytes+1))
		if err != nil {
			return nil, err
		}
		after, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if len(data) > maxFaceFileBytes || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return nil, errors.New("photo changed while reading")
		}
		return data, nil
	}
	thumbnail, _, err := s.db.PhotoThumbnail(ctx, strconv.FormatInt(photo.ID, 10))
	if err != nil {
		return nil, err
	}
	if len(thumbnail) == 0 || len(thumbnail) > maxFaceFileBytes {
		return nil, errors.New("photo cannot be decoded within face detection limits and has no thumbnail")
	}
	cfg, _, err = image.DecodeConfig(bytes.NewReader(thumbnail))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width) > maxFacePixels/int64(cfg.Height) {
		return nil, errors.New("thumbnail cannot be decoded within face detection limits")
	}
	return thumbnail, nil
}

func (s *Server) detectFaces(ctx context.Context) {
	model := s.faceDetector.ModelID()
	total, err := s.db.pendingFaceCount(ctx, model)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("count photos pending face detection", "error", err)
		}
		return
	}
	processed := 0
	update := func() {
		s.detectMu.Lock()
		s.detectProgress.Processed, s.detectProgress.Total = processed, total
		s.detectProgress.Percentage = percentage(processed, total)
		s.detectProgress.Message = "Face detection in progress..."
		s.detectMu.Unlock()
	}
	update()
	var after int64
	for {
		batch, err := s.db.pendingFaces(ctx, model, after)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("load photos pending face detection", "error", err)
			}
			return
		}
		if len(batch) == 0 {
			return
		}
		for _, photo := range batch {
			if ctx.Err() != nil {
				return
			}
			after = photo.ID
			data, err := s.facePhotoData(ctx, photo)
			if err == nil {
				var found []faces.Face
				found, err = s.faceDetector.Detect(ctx, data)
				if err == nil && ctx.Err() == nil {
					err = s.db.saveFaces(ctx, photo, model, found)
				}
			}
			if err != nil && ctx.Err() == nil {
				slog.Warn("face detection skipped photo", "path", photo.Path, "error", err)
			}
			processed++
			update()
		}
	}
}

func (s *Server) faceCrop(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.NotFound(w, r)
		return
	}
	crop, err := s.db.faceCrop(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "face.jpg", time.Time{}, bytes.NewReader(crop))
}

func (s *Server) facesPage(w http.ResponseWriter, r *http.Request) {
	path, photoID, hasPhoto, mapView, ok := splitCollectionPhotoMapPath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	people, err := s.db.facePeople(r.Context())
	if err != nil {
		http.Error(w, "Could not load faces", http.StatusInternalServerError)
		return
	}
	galleries, err := s.db.Collections(r.Context())
	if err != nil {
		http.Error(w, "Could not load galleries", http.StatusInternalServerError)
		return
	}
	if path == "/faces" && !hasPhoto && !mapView {
		s.modelMu.Lock()
		enabled := s.faceEnabled && s.faceDetector != nil
		s.modelMu.Unlock()
		s.render(w, "faces", PageData{Page: "faces", FacePeople: people, Collections: galleries, FaceEnabled: enabled})
		return
	}
	if !strings.HasPrefix(path, "/faces/") {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(path, "/faces/"), 10, 64)
	if err != nil || id < 1 {
		http.NotFound(w, r)
		return
	}
	person, err := s.db.facePerson(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	photos, err := s.db.facePersonPhotos(r.Context(), id)
	if err != nil {
		http.Error(w, "Could not load face collection", http.StatusInternalServerError)
		return
	}
	if mapView {
		if hasPhoto {
			filtered := make([]Photo, 0, 1)
			for _, photo := range photos {
				if photo.ID == photoID {
					filtered = append(filtered, photo)
					break
				}
			}
			photos = filtered
		}
		s.renderCollectionMap(w, r, path, photos)
		return
	}
	if hasPhoto {
		s.renderCollectionPhoto(w, r, photoID, path, person.Name, photos)
		return
	}
	detections, err := s.db.facePersonDetections(r.Context(), id)
	if err != nil {
		http.Error(w, "Could not load face detections", http.StatusInternalServerError)
		return
	}
	collection := Collection{ID: person.ID, Name: person.Name, Count: len(photos)}
	s.render(w, "faces", PageData{Page: "faces", FacePeople: people, FacePerson: &person,
		FaceDetections: detections, Collection: &collection, CollectionName: person.Name,
		Collections: galleries, Photos: photos, ReturnURL: path})
}

func facePathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id < 1 {
		return 0, errors.New("invalid face ID")
	}
	return id, nil
}

func (s *Server) renameFace(w http.ResponseWriter, r *http.Request) {
	id, err := facePathID(r, "id")
	if err == nil {
		err = s.db.renameFacePerson(r.Context(), id, r.FormValue("name"))
	}
	if err != nil {
		http.Error(w, "Could not rename person", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/faces/%d", id), http.StatusSeeOther)
}

func (s *Server) mergeFaces(w http.ResponseWriter, r *http.Request) {
	id, err := facePathID(r, "id")
	target, targetErr := strconv.ParseInt(r.FormValue("target"), 10, 64)
	if err != nil || targetErr != nil || target < 1 {
		http.Error(w, "Choose another person", http.StatusBadRequest)
		return
	}
	if err := s.db.mergeFacePeople(r.Context(), id, target); err != nil {
		http.Error(w, "Could not merge people", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/faces/%d", target), http.StatusSeeOther)
}

func (s *Server) moveFace(w http.ResponseWriter, r *http.Request) {
	id, err := facePathID(r, "id")
	faceID, faceErr := strconv.ParseInt(r.FormValue("face_id"), 10, 64)
	target, targetErr := strconv.ParseInt(r.FormValue("target"), 10, 64)
	if err != nil || faceErr != nil || faceID < 1 || targetErr != nil || target < 0 {
		http.Error(w, "Invalid face or person", http.StatusBadRequest)
		return
	}
	if err := s.db.moveFace(r.Context(), id, faceID, target); err != nil {
		http.Error(w, "Could not move face", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/faces/%d", id), http.StatusSeeOther)
}

func (s *Server) removeFace(w http.ResponseWriter, r *http.Request) {
	id, err := facePathID(r, "id")
	faceID, faceErr := strconv.ParseInt(r.FormValue("face_id"), 10, 64)
	if err != nil || faceErr != nil || faceID < 1 {
		http.Error(w, "Invalid face", http.StatusBadRequest)
		return
	}
	if err := s.db.removeFace(r.Context(), id, faceID); err != nil {
		http.Error(w, "Could not remove face", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/faces/%d", id), http.StatusSeeOther)
}
