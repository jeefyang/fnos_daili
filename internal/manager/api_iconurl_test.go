package manager

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPIIconURLDownloadsImage(t *testing.T) {
	s, _ := newTestService(t)
	h := s.Handler(http.FileServerFS(UI()))

	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(testPNGDataURL(t, 48, 32), "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	img := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(raw)
	}))
	defer img.Close()

	body, err := json.Marshal(map[string]any{"url": img.URL + "/icon.png", "allow_loopback": true})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://example.com/api/icon-url", bytes.NewReader(body))
	req.Header.Set("X-CSRF-Token", s.Token())
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("icon-url status = %d body = %s", rec.Code, rec.Body)
	}
	var got struct {
		IconData string `json:"icon_data"`
		URL      string `json:"url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.IconData, "data:image/png;base64,") {
		t.Fatalf("icon_data = %q", got.IconData)
	}
	if got.URL != img.URL+"/icon.png" {
		t.Fatalf("url = %q", got.URL)
	}
}

func TestAPIIconURLRejectsNonImage(t *testing.T) {
	s, _ := newTestService(t)
	h := s.Handler(http.FileServerFS(UI()))

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not an image</html>"))
	}))
	defer page.Close()

	body, err := json.Marshal(map[string]any{"url": page.URL, "allow_loopback": true})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://example.com/api/icon-url", bytes.NewReader(body))
	req.Header.Set("X-CSRF-Token", s.Token())
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-image status = %d body = %s", rec.Code, rec.Body)
	}
}

func TestAPIIconURLRejectsBadScheme(t *testing.T) {
	s, _ := newTestService(t)
	h := s.Handler(http.FileServerFS(UI()))
	body, err := json.Marshal(map[string]any{"url": "file:///etc/passwd"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://example.com/api/icon-url", bytes.NewReader(body))
	req.Header.Set("X-CSRF-Token", s.Token())
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad scheme status = %d body = %s", rec.Code, rec.Body)
	}
}
