package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"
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
	current, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) ||
		!os.SameFile(after, current) || after.Size() != current.Size() || !after.ModTime().Equal(current.ModTime()) {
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
	s.setIndexPhase("Checking file hashes", len(paths))
	slog.Info("Checking file hashes", "files", len(paths))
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

	type cachedHash struct {
		size, mtime int64
		hash        string
	}
	cache := make(map[string]cachedHash)
	rows, err = s.db.sql.QueryContext(ctx, `SELECT path, size, mtime_ns, hash FROM file_hash_cache`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var path string
		var c cachedHash
		if err := rows.Scan(&path, &c.size, &c.mtime, &c.hash); err != nil {
			rows.Close()
			return nil, nil, err
		}
		cache[path] = c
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
	lastLog := time.Now()
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		relative, err := filepath.Rel(s.config.PhotoRoot, path)
		if err != nil {
			return nil, nil, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, nil, fmt.Errorf("stat %q: %w", relative, err)
		}
		cached := cache[relative]
		hash := cached.hash
		if hash == "" || cached.size != info.Size() || cached.mtime != info.ModTime().UnixNano() {
			hash, err = contentHash(ctx, path)
			if err != nil {
				return nil, nil, fmt.Errorf("hash %q: %w", relative, err)
			}
			after, err := os.Stat(path)
			if err != nil {
				return nil, nil, fmt.Errorf("stat %q: %w", relative, err)
			}
			if !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
				return nil, nil, fmt.Errorf("file changed while hashing: %s", relative)
			}
			if _, err := s.db.sql.ExecContext(ctx, `INSERT INTO file_hash_cache(path, size, mtime_ns, hash) VALUES (?, ?, ?, ?)
				ON CONFLICT(path) DO UPDATE SET size=excluded.size, mtime_ns=excluded.mtime_ns, hash=excluded.hash`,
				relative, info.Size(), info.ModTime().UnixNano(), hash); err != nil {
				return nil, nil, fmt.Errorf("cache hash %q: %w", relative, err)
			}
		}
		hashes[path] = hash
		found[relative] = hash
		byHash[hash] = append(byHash[hash], relative)
		if previous, ok := known[relative]; !ok || previous.missing || previous.hash != hash {
			newPaths = append(newPaths, path)
		}
		s.incrementIndexProgress()
		if time.Since(lastLog) >= 30*time.Second {
			slog.Info("Checking file hashes", "processed", len(found), "total", len(paths))
			lastLog = time.Now()
		}
	}
	slog.Info("File hashes checked", "files", len(paths))
	s.setIndexPhase("Reconciling file paths", 0)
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
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS reconcile_paths (path TEXT PRIMARY KEY)`); err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM reconcile_paths`); err != nil {
		return nil, nil, err
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO reconcile_paths (path) VALUES (?)`)
	if err != nil {
		return nil, nil, err
	}
	for path := range found {
		if _, err := insert.ExecContext(ctx, path); err != nil {
			insert.Close()
			return nil, nil, err
		}
	}
	if err := insert.Close(); err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE photos SET missing = NOT EXISTS (SELECT 1 FROM reconcile_paths WHERE reconcile_paths.path = photos.path)
		WHERE missing != NOT EXISTS (SELECT 1 FROM reconcile_paths WHERE reconcile_paths.path = photos.path)`); err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM file_hash_cache WHERE path NOT IN (SELECT path FROM reconcile_paths)`); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return hashes, newPaths, nil
}
