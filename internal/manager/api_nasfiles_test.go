package manager

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPINASFilesListsRootsAndImages(t *testing.T) {
	s, _ := newTestService(t)
	root := t.TempDir()
	s.cfg.FileRoots = []string{root}
	if err := os.MkdirAll(filepath.Join(root, "icons"), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(testPNGDataURL(t, 32, 32), "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	imagePath := filepath.Join(root, "icons", "home.png")
	if err := os.WriteFile(imagePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := s.Handler(http.FileServerFS(UI()))

	get := func(target string) (*httptest.ResponseRecorder, nasListResponse) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out nasListResponse
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode %s: %v", target, err)
			}
		}
		return rec, out
	}

	rec, roots := get("http://example.com/api/nas-files")
	if rec.Code != http.StatusOK || !roots.Roots || len(roots.Entries) != 1 || roots.Entries[0].Path != root {
		t.Fatalf("roots status = %d body = %s", rec.Code, rec.Body)
	}

	rec, listing := get("http://example.com/api/nas-files?path=" + url.QueryEscape(root))
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d body = %s", rec.Code, rec.Body)
	}
	var sawDir, sawText bool
	for _, e := range listing.Entries {
		switch e.Name {
		case "icons":
			sawDir = e.Dir
		case "notes.txt":
			sawText = true
		}
	}
	if !sawDir || sawText || len(listing.Entries) != 1 {
		t.Fatalf("listing = %+v", listing.Entries)
	}

	rec, sub := get("http://example.com/api/nas-files?path=" + url.QueryEscape(filepath.Join(root, "icons")))
	if rec.Code != http.StatusOK || len(sub.Entries) != 1 || sub.Entries[0].Name != "home.png" {
		t.Fatalf("sub status = %d body = %s", rec.Code, rec.Body)
	}
	if sub.Parent != root {
		t.Fatalf("parent = %q, want %q", sub.Parent, root)
	}

	rec, _ = get("http://example.com/api/nas-files?path=" + url.QueryEscape(filepath.Join(root, "..")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("outside root status = %d", rec.Code)
	}
}

type nasListResponse struct {
	Path    string     `json:"path"`
	Parent  string     `json:"parent"`
	Roots   bool       `json:"roots"`
	Entries []nasEntry `json:"entries"`
}
