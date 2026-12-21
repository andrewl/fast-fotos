package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func contentHash(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, contextReader{ctx, f}); err != nil {
		return "", err
	}
	after, err := f.Stat()
	if err != nil {
		return "", err
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", fmt.Errorf("file changed while hashing: %s", path)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// reconcilePhotoPaths matches only one-to-one moves and never removes missing photos.
func (s *Server) reconcilePhotoPaths(ctx context.Context) (map[string]string, []string, error) {
	paths, err := photoPaths(s.config.PhotoRoot)
	if err != nil {
		return nil, nil, err
	}
	type record struct {
		path, hash string
		missing    bool
	}
	rows, err := s.db.sql.QueryContext(ctx, `SELECT path, COALESCE(content_hash, ''), missing FROM photos`)
	if err != nil {
		return nil, nil, err
	}
	var records []record
	known := make(map[string]record)
	for rows.Next() {
		var r record
		if err := rows.Scan(&r.path, &r.hash, &r.missing); err != nil {
			rows.Close()
			return nil, nil, err
		}
		records = append(records, r)
		known[r.path] = r
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}

	hashes := make(map[string]string, len(paths))
	found := make(map[string]string, len(paths))
	byHash := make(map[string][]string)
	var newPaths []string
	for _, path := range paths {
		relative, err := filepath.Rel(s.config.PhotoRoot, path)
		if err != nil {
			return nil, nil, err
		}
		hash, err := contentHash(ctx, path)
		if err != nil {
			return nil, nil, fmt.Errorf("hash %q: %w", relative, err)
		}
		hashes[path] = hash
		found[relative] = hash
		byHash[hash] = append(byHash[hash], relative)
		if previous, ok := known[relative]; !ok || previous.missing || previous.hash != hash {
			newPaths = append(newPaths, path)
		}
	}
	missing := make(map[string][]string)
	for _, r := range records {
		if _, ok := found[r.path]; !ok && r.hash != "" {
			missing[r.hash] = append(missing[r.hash], r.path)
		}
	}
	tx, err := s.db.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	for hash, oldPaths := range missing {
		candidates := byHash[hash]
		if len(oldPaths) != 1 || len(candidates) != 1 {
			continue
		}
		if _, exists := known[candidates[0]]; exists {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE photos SET path = ? WHERE path = ?`, candidates[0], oldPaths[0]); err != nil {
			return nil, nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE photos SET missing = 1`); err != nil {
		return nil, nil, err
	}
	for path := range found {
		if _, err := tx.ExecContext(ctx, `UPDATE photos SET missing = 0 WHERE path = ?`, path); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return hashes, newPaths, nil
}
