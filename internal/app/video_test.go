package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestVideoMIMEAcrossEndpoints(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	db, err := OpenDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	templates, err := parseTemplates()
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{db: db, templates: templates, config: Config{PhotoRoot: root}}
	for i, tt := range []struct{ ext, mime string }{
		{".3gp", "video/3gpp"}, {".AVI", "video/x-msvideo"},
		{".flv", "video/x-flv"}, {".m4v", "video/mp4"},
		{".mkv", "video/x-matroska"}, {".mov", "video/quicktime"},
		{".mp4", "video/mp4"}, {".mpeg", "video/mpeg"},
		{".mpg", "video/mpeg"}, {".mts", "video/mp2t"},
		{".webm", "video/webm"}, {".wmv", "video/x-ms-wmv"},
	} {
		t.Run(tt.ext, func(t *testing.T) {
			path := "video" + tt.ext
			if err := os.WriteFile(filepath.Join(root, path), []byte("video bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			if err := db.UpsertPhoto(ctx, PhotoRecord{Path: path, MediaType: "video", TakenAt: now, IndexedAt: now}); err != nil {
				t.Fatal(err)
			}
			id := int64(i + 1)
			photo := Photo{ID: id, Path: path, MediaType: "video"}
			page := httptest.NewRecorder()
			server.render(page, "image", PageData{Photo: &photo, Selected: map[int64]bool{}})
			if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `type="`+tt.mime+`"`) {
				t.Fatalf("image page status/type = %d, %s", page.Code, page.Body.String())
			}
			didl := dlnaItemDIDL(server, photo, "test")
			if !strings.Contains(didl, `protocolInfo="http-get:*:`+tt.mime+`:*"`) {
				t.Fatalf("DLNA item type: %s", didl)
			}
			for route, handler := range map[string]http.HandlerFunc{
				"/photos/":        server.photoFile,
				"/dlna/resource/": server.dlnaResource,
			} {
				response := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet, route+strconv.FormatInt(id, 10), nil)
				request.Header.Set("Range", "bytes=0-4")
				handler(response, request)
				if response.Code != http.StatusPartialContent || response.Header().Get("Content-Type") != tt.mime || response.Body.String() != "video" {
					t.Errorf("%s: status=%d type=%q body=%q", route, response.Code, response.Header().Get("Content-Type"), response.Body.String())
				}
			}
		})
	}
}
