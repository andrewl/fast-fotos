package app

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"strings"

	"github.com/andrewl/fast-fotos/internal/faces"
)

type FacePerson struct {
	ID      int64
	Name    string
	Count   int
	CoverID int64
}

type FaceDetection struct {
	ID      int64
	PhotoID int64
}

type pendingFacePhoto struct {
	ID   int64
	Path string
	Hash string
}

func (d *DB) isFaceCollection(ctx context.Context, id int64) (bool, error) {
	var exists bool
	err := d.sql.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM face_people WHERE collection_id = ?)`, id).Scan(&exists)
	return exists, err
}

func (d *DB) faceEnabled(ctx context.Context) (bool, error) {
	var value string
	err := d.sql.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'face_detection'`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return value == "enabled", err
}

func (d *DB) setFaceEnabled(ctx context.Context, enabled bool) error {
	value := "disabled"
	if enabled {
		value = "enabled"
	}
	_, err := d.sql.ExecContext(ctx, `INSERT INTO app_settings(key, value) VALUES ('face_detection', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, value)
	return err
}

func (d *DB) clearFaces(ctx context.Context) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO app_settings(key, value) VALUES ('face_detection', 'disabled')
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collections WHERE id IN (SELECT collection_id FROM face_people)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM face_scans`); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) facePeople(ctx context.Context) ([]FacePerson, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT fp.collection_id,
		COALESCE(NULLIF(fp.name, ''), 'Unknown ' || fp.collection_id),
		COUNT(DISTINCT fd.photo_id),
		(SELECT f.id FROM face_detections f JOIN photos p2 ON p2.id = f.photo_id
		 WHERE f.person_id = fp.collection_id AND p2.missing = 0
		 ORDER BY p2.taken_at DESC, p2.id DESC, f.id DESC LIMIT 1)
		FROM face_people fp JOIN face_detections fd ON fd.person_id = fp.collection_id
		JOIN photos p ON p.id = fd.photo_id AND p.missing = 0
		GROUP BY fp.collection_id ORDER BY MAX(p.taken_at) DESC, fp.collection_id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var people []FacePerson
	for rows.Next() {
		var p FacePerson
		if err := rows.Scan(&p.ID, &p.Name, &p.Count, &p.CoverID); err != nil {
			return nil, err
		}
		people = append(people, p)
	}
	return people, rows.Err()
}

func (d *DB) facePerson(ctx context.Context, id int64) (FacePerson, error) {
	var p FacePerson
	err := d.sql.QueryRowContext(ctx, `SELECT collection_id, COALESCE(NULLIF(name, ''), 'Unknown ' || collection_id)
		FROM face_people WHERE collection_id = ?`, id).Scan(&p.ID, &p.Name)
	return p, err
}

func (d *DB) facePersonPhotos(ctx context.Context, id int64) ([]Photo, error) {
	return d.queryPhotos(ctx, `SELECT `+photoColumns+` FROM photos p
		WHERE p.missing = 0 AND EXISTS (SELECT 1 FROM collection_photos cp
			WHERE cp.collection_id = ? AND cp.photo_path = p.path)
		ORDER BY p.taken_at ASC, p.id ASC`, id)
}

func (d *DB) facePersonDetections(ctx context.Context, id int64) ([]FaceDetection, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT f.id, f.photo_id FROM face_detections f
		JOIN photos p ON p.id = f.photo_id WHERE f.person_id = ? AND p.missing = 0
		ORDER BY p.taken_at DESC, p.id DESC, f.id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []FaceDetection
	for rows.Next() {
		var f FaceDetection
		if err := rows.Scan(&f.ID, &f.PhotoID); err != nil {
			return nil, err
		}
		result = append(result, f)
	}
	return result, rows.Err()
}

func (d *DB) faceCrop(ctx context.Context, id int64) ([]byte, error) {
	var crop []byte
	err := d.sql.QueryRowContext(ctx, `SELECT f.crop FROM face_detections f
		JOIN photos p ON p.id = f.photo_id WHERE f.id = ? AND p.missing = 0`, id).Scan(&crop)
	return crop, err
}

func (d *DB) pendingFaces(ctx context.Context, model string, after int64) ([]pendingFacePhoto, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT p.id, p.path, COALESCE(p.content_hash, '')
		FROM photos p LEFT JOIN face_scans fs ON fs.photo_id = p.id
		WHERE p.missing = 0 AND p.media_type = 'photo' AND p.id > ?
		AND (fs.photo_id IS NULL OR fs.content_hash <> COALESCE(p.content_hash, '') OR fs.model_id <> ?)
		ORDER BY p.id LIMIT 50`, after, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var photos []pendingFacePhoto
	for rows.Next() {
		var p pendingFacePhoto
		if err := rows.Scan(&p.ID, &p.Path, &p.Hash); err != nil {
			return nil, err
		}
		photos = append(photos, p)
	}
	return photos, rows.Err()
}

func (d *DB) pendingFaceCount(ctx context.Context, model string) (int, error) {
	var count int
	err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM photos p LEFT JOIN face_scans fs ON fs.photo_id = p.id
		WHERE p.missing = 0 AND p.media_type = 'photo'
		AND (fs.photo_id IS NULL OR fs.content_hash <> COALESCE(p.content_hash, '') OR fs.model_id <> ?)`, model).Scan(&count)
	return count, err
}

func encodeEmbedding(vector []float32) ([]byte, error) {
	if len(vector) == 0 || len(vector) > 4096 {
		return nil, errors.New("invalid face embedding")
	}
	data := make([]byte, len(vector)*4)
	var sum float64
	for i, v := range vector {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, errors.New("invalid face embedding")
		}
		sum += float64(v) * float64(v)
		binary.LittleEndian.PutUint32(data[i*4:], math.Float32bits(v))
	}
	if sum == 0 {
		return nil, errors.New("empty face embedding")
	}
	return data, nil
}

func faceSimilarity(a, b []byte) float64 {
	if len(a) == 0 || len(a) != len(b) || len(a)%4 != 0 {
		return -1
	}
	var dot, aa, bb float64
	for i := 0; i < len(a); i += 4 {
		x := float64(math.Float32frombits(binary.LittleEndian.Uint32(a[i:])))
		y := float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i:])))
		dot += x * y
		aa += x * x
		bb += y * y
	}
	if aa == 0 || bb == 0 {
		return -1
	}
	return dot / math.Sqrt(aa*bb)
}

type storedFace struct {
	personID int64
	photoID  int64
	bounds   image.Rectangle
	vector   []byte
	model    string
}

func overlapFace(a, b image.Rectangle) float64 {
	intersection := a.Intersect(b)
	if intersection.Empty() {
		return 0
	}
	area := intersection.Dx() * intersection.Dy()
	union := a.Dx()*a.Dy() + b.Dx()*b.Dy() - area
	return float64(area) / float64(union)
}

func createFacePerson(ctx context.Context, tx *loggedTx) (int64, error) {
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO collections(name)
		VALUES ('__face_' || lower(hex(randomblob(16)))) RETURNING id`).Scan(&id); err != nil {
		return 0, err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO face_people(collection_id) VALUES (?)`, id)
	return id, err
}

func (d *DB) saveFaces(ctx context.Context, photo pendingFacePhoto, model string, found []faces.Face) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var path, hash string
	if err := tx.QueryRowContext(ctx, `SELECT path, COALESCE(content_hash, '') FROM photos WHERE id = ? AND missing = 0`, photo.ID).Scan(&path, &hash); err != nil {
		return err
	}
	if hash != photo.Hash || path != photo.Path {
		return errors.New("photo changed while detecting faces")
	}
	var previousHash string
	err = tx.QueryRowContext(ctx, `SELECT content_hash FROM face_scans WHERE photo_id = ?`, photo.ID).Scan(&previousHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT person_id, photo_id, left, top, right, bottom, embedding, model_id
		FROM face_detections WHERE model_id = ? OR photo_id = ?`, model, photo.ID)
	if err != nil {
		return err
	}
	var prior []storedFace
	for rows.Next() {
		var f storedFace
		if err := rows.Scan(&f.personID, &f.photoID, &f.bounds.Min.X, &f.bounds.Min.Y,
			&f.bounds.Max.X, &f.bounds.Max.Y, &f.vector, &f.model); err != nil {
			rows.Close()
			return err
		}
		prior = append(prior, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if _, err := tx.ExecContext(ctx, `DELETE FROM face_detections WHERE photo_id = ?`, photo.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_photos WHERE photo_path = ?
		AND collection_id IN (SELECT collection_id FROM face_people)`, path); err != nil {
		return err
	}
	used := make(map[int64]bool)
	for _, face := range found {
		vector, err := encodeEmbedding(face.Embedding)
		if err != nil || len(face.Crop) == 0 || face.Bounds.Empty() {
			return errors.New("invalid face detection")
		}
		var bestPerson int64
		best, second := 0.0, 0.0
		// Prefer a previously assigned face at the same location when reprocessing.
		for _, old := range prior {
			if old.photoID != photo.ID || used[old.personID] || overlapFace(old.bounds, face.Bounds) < 0.5 {
				continue
			}
			score := faceSimilarity(vector, old.vector)
			if old.model != model {
				if hash == "" || previousHash != hash || overlapFace(old.bounds, face.Bounds) < 0.75 {
					continue
				}
				score = overlapFace(old.bounds, face.Bounds)
			}
			if score > 0.60 && score > best {
				best, bestPerson = score, old.personID
			}
		}
		if bestPerson == 0 {
			scores := make(map[int64]float64)
			for _, old := range prior {
				if old.photoID == photo.ID || used[old.personID] {
					continue
				}
				if score := faceSimilarity(vector, old.vector); score > scores[old.personID] {
					scores[old.personID] = score
				}
			}
			best = 0
			for person, score := range scores {
				if score > best {
					second, best, bestPerson = best, score, person
				} else if score > second {
					second = score
				}
			}
			if best < 0.55 || best-second < 0.08 {
				bestPerson = 0
			}
		}
		if bestPerson == 0 {
			bestPerson, err = createFacePerson(ctx, tx)
			if err != nil {
				return err
			}
		}
		used[bestPerson] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO face_detections
			(photo_id, person_id, left, top, right, bottom, embedding, crop, model_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, photo.ID, bestPerson, face.Bounds.Min.X, face.Bounds.Min.Y,
			face.Bounds.Max.X, face.Bounds.Max.Y, vector, face.Crop, model); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO collection_photos(collection_id, photo_path) VALUES (?, ?)`, bestPerson, path); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO face_scans(photo_id, content_hash, model_id) VALUES (?, ?, ?)
		ON CONFLICT(photo_id) DO UPDATE SET content_hash = excluded.content_hash, model_id = excluded.model_id`,
		photo.ID, hash, model); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) renameFacePerson(ctx context.Context, id int64, name string) error {
	name = strings.TrimSpace(name)
	if len([]rune(name)) > 100 {
		return errors.New("name must be at most 100 characters")
	}
	result, err := d.sql.ExecContext(ctx, `UPDATE face_people SET name = ? WHERE collection_id = ?`, name, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (d *DB) moveFace(ctx context.Context, source, faceID, target int64) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var path string
	if err := tx.QueryRowContext(ctx, `SELECT p.path FROM face_detections f JOIN photos p ON p.id = f.photo_id
		WHERE f.id = ? AND f.person_id = ?`, faceID, source).Scan(&path); err != nil {
		return err
	}
	if target == 0 {
		target, err = createFacePerson(ctx, tx)
		if err != nil {
			return err
		}
	} else {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM face_people WHERE collection_id = ?)`, target).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return sql.ErrNoRows
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE face_detections SET person_id = ? WHERE id = ?`, target, faceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO collection_photos(collection_id, photo_path) VALUES (?, ?)`, target, path); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_photos WHERE collection_id = ? AND photo_path = ?
		AND NOT EXISTS (SELECT 1 FROM face_detections f JOIN photos p ON p.id = f.photo_id WHERE f.person_id = ? AND p.path = ?)`,
		source, path, source, path); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) mergeFacePeople(ctx context.Context, source, target int64) error {
	if source == target || source < 1 || target < 1 {
		return errors.New("choose another person")
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM face_people WHERE collection_id IN (?, ?)`, source, target).Scan(&count); err != nil {
		return err
	}
	if count != 2 {
		return sql.ErrNoRows
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO collection_photos(collection_id, photo_path)
		SELECT ?, photo_path FROM collection_photos WHERE collection_id = ?`, target, source); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE face_detections SET person_id = ? WHERE person_id = ?`, target, source); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collections WHERE id = ?`, source); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) removeFace(ctx context.Context, person, faceID int64) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var path string
	if err := tx.QueryRowContext(ctx, `SELECT p.path FROM face_detections f JOIN photos p ON p.id = f.photo_id
		WHERE f.id = ? AND f.person_id = ?`, faceID, person).Scan(&path); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM face_detections WHERE id = ?`, faceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_photos WHERE collection_id = ? AND photo_path = ?
		AND NOT EXISTS (SELECT 1 FROM face_detections f JOIN photos p ON p.id = f.photo_id WHERE f.person_id = ? AND p.path = ?)`,
		person, path, person, path); err != nil {
		return err
	}
	return tx.Commit()
}

func (p FacePerson) String() string {
	return fmt.Sprintf("%s (%d)", p.Name, p.Count)
}
