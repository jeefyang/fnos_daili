package manager

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func localIPv4(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipnet.IP.To4()
		if ip != nil && !ip.IsLoopback() {
			return ip.String()
		}
	}
	t.Skip("no non-loopback IPv4 address")
	return ""
}

func TestCreateKeepsLanDirect(t *testing.T) {
	s, _ := newTestService(t)
	in := input()
	in.LanDirect = true
	got, err := s.Create(in)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Spec.LanDirect {
		t.Fatal("lan_direct was not persisted")
	}
}

func TestCreateRewritesLocalIPTarget(t *testing.T) {
	local := localIPv4(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	s, _ := newTestService(t)
	s.cfg.LocalIPs = []string{local}
	in := input()
	in.TargetURL = fmt.Sprintf("http://%s:%d", local, port)
	in.Mode = "reverse"

	got, err := s.Create(in)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("http://127.0.0.1:%d", port)
	if got.Spec.TargetURL != want {
		t.Fatalf("target = %q, want %q", got.Spec.TargetURL, want)
	}
	if !got.Spec.AllowLoopback {
		t.Fatal("allow_loopback was not enabled")
	}
	if got.Notice == "" {
		t.Fatal("no notice for the rewritten target")
	}
}

func TestCreateDirectModeKeepsLocalIP(t *testing.T) {
	local := localIPv4(t)
	s, _ := newTestService(t)
	s.cfg.LocalIPs = []string{local}
	in := input()
	in.TargetURL = "http://" + local + ":3080"
	in.Mode = "direct"

	got, err := s.Create(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec.TargetURL != in.TargetURL {
		t.Fatalf("direct target = %q, want %q", got.Spec.TargetURL, in.TargetURL)
	}
}

func TestCreateLocalhostNeedsAllowLoopback(t *testing.T) {
	s, _ := newTestService(t)
	in := input()
	in.TargetURL = "http://localhost:3080"

	if _, err := s.Create(in); err == nil || !strings.Contains(err.Error(), "允许本机目标") {
		t.Fatalf("localhost without allow_loopback error = %v", err)
	}

	in.AllowLoopback = true
	got, err := s.Create(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec.TargetURL != "http://localhost:3080" {
		t.Fatalf("localhost target = %q, want it kept as entered", got.Spec.TargetURL)
	}
	if got.Notice != "" {
		t.Fatalf("localhost rewrite notice = %q, want none", got.Notice)
	}
}

func TestTestTargetSuggestsLoopback(t *testing.T) {
	// 127.0.0.2 is a loopback alias with nothing listening on it, so the
	// primary dial fails fast while 127.0.0.1 reaches the test listener.
	local := "127.0.0.2"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	s, _ := newTestService(t)
	s.cfg.LocalIPs = []string{local}
	h := s.Handler(http.FileServerFS(UI()))
	body, err := json.Marshal(map[string]any{
		"target_url":     fmt.Sprintf("http://%s:%d", local, port),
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
		LocalTarget     bool   `json:"local_target"`
		LoopbackOK      bool   `json:"loopback_ok"`
		SuggestedTarget string `json:"suggested_target"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("http://127.0.0.1:%d", port)
	if !got.LocalTarget || !got.LoopbackOK || got.SuggestedTarget != want {
		t.Fatalf("test-target = %+v, want suggested %q", got, want)
	}
}
