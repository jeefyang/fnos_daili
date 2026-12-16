package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/jeefyang/fnos_daili/internal/guard"
)

func httpURL(t *testing.T, raw string) (*url.URL, int) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port := 80
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	}
	return u, port
}

func TestDetectTargetHTTPSRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://"+r.Host+"/login")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer srv.Close()
	u, port := httpURL(t, srv.URL)
	got, ok := detectTargetHTTPS(context.Background(), &guard.Guard{AllowLoopback: true}, u, port)
	if !ok {
		t.Fatal("detectTargetHTTPS() did not flag an HTTPS redirect")
	}
	if want := "https://" + u.Host; got != want {
		t.Fatalf("https target = %q, want %q", got, want)
	}
}

func TestDetectTargetHTTPSTLSOnly(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	u, port := httpURL(t, srv.URL)
	u.Scheme = "http"
	got, ok := detectTargetHTTPS(context.Background(), &guard.Guard{AllowLoopback: true}, u, port)
	if !ok {
		t.Fatal("detectTargetHTTPS() did not flag a TLS-only port")
	}
	if want := "https://" + u.Host; got != want {
		t.Fatalf("https target = %q, want %q", got, want)
	}
}

func TestDetectTargetHTTPSPlainHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	u, port := httpURL(t, srv.URL)
	if got, ok := detectTargetHTTPS(context.Background(), &guard.Guard{AllowLoopback: true}, u, port); ok {
		t.Fatalf("detectTargetHTTPS() flagged plain HTTP as %q", got)
	}
}

func TestTestTargetReportsNeedsHTTPS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://"+r.Host+"/")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	s, _ := newTestService(t)
	h := s.Handler(http.FileServerFS(UI()))
	body, err := json.Marshal(map[string]any{
		"target_url":     srv.URL,
		"mode":           "reverse",
		"allow_loopback": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://example.com/api/test-target", bytes.NewReader(body))
	req.Header.Set("X-CSRF-Token", s.Token())
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	var got struct {
		Reachable   bool   `json:"reachable"`
		NeedsHTTPS  bool   `json:"needs_https"`
		HTTPSTarget string `json:"https_target"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(srv.URL, "http://", "https://", 1)
	if !got.Reachable || !got.NeedsHTTPS || got.HTTPSTarget != want {
		t.Fatalf("test-target = %+v, want needs_https target %q", got, want)
	}
}
