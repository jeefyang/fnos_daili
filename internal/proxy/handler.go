package proxy

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jeefyang/fnos_daili/internal/dnsx"
	"github.com/jeefyang/fnos_daili/internal/guard"
	"github.com/jeefyang/fnos_daili/internal/proxyconfig"
	"github.com/jeefyang/fnos_daili/internal/spec"
	"golang.org/x/crypto/bcrypt"
)

const (
	privateClientIPHeader = "X-Daili-Client-IP"
	privateEntryProto     = "X-Daili-Entry-Proto"
)

type ctxKey int

const requestIDKey ctxKey = iota

type Options struct {
	Logger   *log.Logger
	Resolver guard.Resolver
	CGIDial  func(ctx context.Context, network, address string) (net.Conn, error)
	// Root serves the entry at the origin root (independent TCP port). The
	// default keeps the CGI prefix used by index.cgi entries.
	Root bool
}

type Handler struct {
	cfg        *proxyconfig.Config
	target     *url.URL
	prefix     string
	entryPath  string
	entryQuery string
	guard      *guard.Guard
	resolver   guard.Resolver
	proxy      *httputil.ReverseProxy
	logger     *log.Logger
}

func New(cfg *proxyconfig.Config, opts Options) (*Handler, error) {
	if cfg == nil {
		return nil, errors.New("nil config")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	target, err := cfg.TargetURL()
	if err != nil {
		return nil, fmt.Errorf("target: %w", err)
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	prefix := EntryPrefix(cfg.AppName)
	if opts.Root {
		prefix = ""
	}
	entryPath, entryQuery := spec.SplitEntryPath(cfg.Path)
	h := &Handler{
		cfg:        cfg,
		target:     target,
		prefix:     prefix,
		entryPath:  entryPath,
		entryQuery: entryQuery,
		logger:     logger,
	}
	if cfg.Direct() {
		return h, nil
	}
	h.resolver = opts.Resolver
	if h.resolver == nil && cfg.DNS != "" {
		h.resolver = dnsx.New(cfg.DNS)
	}
	h.guard = &guard.Guard{AllowLoopback: cfg.Guard.AllowLoopback, Resolver: h.resolver}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = h.guard.CheckHost(ctx, target.Hostname(), targetPort(target))
	if err != nil {
		var re *guard.ResolveError
		if errors.As(err, &re) {
			logger.Printf("startup target %s: %v", target.Host, err)
		} else {
			return nil, fmt.Errorf("target rejected: %w", err)
		}
	}
	h.proxy = h.newReverseProxy()
	return h, nil
}

func EntryPrefix(appname string) string {
	return "/cgi/ThirdParty/" + appname + "/index.cgi"
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := newRequestID()
	w.Header().Set("X-Request-Id", id)
	r = r.WithContext(context.WithValue(r.Context(), requestIDKey, id))
	rw := &responseWriter{ResponseWriter: w, status: 200}
	start := time.Now()
	defer func() {
		h.logger.Printf("%s %s %s %s %d %d %s", id, h.cfg.AppName, r.Method, r.URL.Path, rw.status, rw.bytes, time.Since(start))
	}()

	if h.cfg.BasicAuth != nil {
		user, pass, ok := r.BasicAuth()
		userOK := subtle.ConstantTimeCompare([]byte(user), []byte(h.cfg.BasicAuth.Username)) == 1
		passErr := bcrypt.CompareHashAndPassword([]byte(h.cfg.BasicAuth.PasswordHash), []byte(pass))
		if !ok || !userOK || passErr != nil {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Basic realm="%s"`, h.cfg.AppName))
			writeError(w, id, 401, "Authentication required")
			return
		}
		r.Header.Del("Authorization")
		r.Header.Del("Proxy-Authorization")
	}
	if location := h.entryRedirect(r); location != "" {
		// The desktop entry and FN Connect open the entry path; a browser that
		// lands on the origin root should follow it instead of the target root.
		w.Header().Set("Location", location)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusFound)
		return
	}
	if h.cfg.Direct() {
		h.redirect(rw, r)
		return
	}
	if h.cfg.LanDirect && h.lanDirect(rw, r) {
		return
	}
	h.proxy.ServeHTTP(rw, r)
}

// entryRedirect returns where a browser landing on the origin root should go,
// or "" to serve the request as is. It applies the entry path and its query so
// the desktop entry, FN Connect and a bare visit all end up in the same place.
func (h *Handler) entryRedirect(r *http.Request) string {
	if r.URL.Path != "/" || !isNavigation(r) {
		return ""
	}
	switch {
	case h.entryPath != "":
		location := h.entryPath + "/"
		if h.entryQuery != "" {
			location += "?" + h.entryQuery
		} else if r.URL.RawQuery != "" {
			location += "?" + r.URL.RawQuery
		}
		return location
	case h.entryQuery != "" && r.URL.RawQuery != h.entryQuery:
		return "/?" + h.entryQuery
	}
	return ""
}

func (h *Handler) redirect(w http.ResponseWriter, r *http.Request) {
	clean := path.Clean("/" + r.URL.Path)
	if strings.HasPrefix(clean, "//") {
		clean = "/"
	}
	location := h.target.Scheme + "://" + h.target.Host + clean
	if r.URL.RawQuery != "" {
		location += "?" + r.URL.RawQuery
	}
	w.Header().Set("Location", location)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

// lanDirect sends a LAN browser straight to the original target. A loopback
// target is rewritten to the hostname the browser used to reach this app, so
// http://localhost:3080 behind http://nas:20001 becomes http://nas:3080.
func (h *Handler) lanDirect(w http.ResponseWriter, r *http.Request) bool {
	if !h.shouldLanDirect(r) {
		return false
	}
	target := *h.target
	host := requestHostname(r.Host)
	if isLoopbackAddress(target.Hostname()) {
		target.Host = urlHost(host, target.Port())
	}
	if strings.EqualFold(target.Host, r.Host) {
		return false
	}
	clean := path.Clean("/" + r.URL.Path)
	if strings.HasPrefix(clean, "//") {
		clean = "/"
	}
	target.Path = clean
	target.RawPath = ""
	target.RawQuery = r.URL.RawQuery
	target.Fragment = ""
	location := target.String()
	w.Header().Set("Location", location)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
	h.logger.Printf("%s lan-direct %s -> %s", requestID(r), r.Host, location)
	return true
}

func (h *Handler) shouldLanDirect(r *http.Request) bool {
	if !h.cfg.LanDirect || h.cfg.Direct() {
		return false
	}
	if !isNavigation(r) {
		return false
	}
	host := requestHostname(r.Host)
	if host == "" {
		return false
	}
	if isLocalHostname(host) {
		return true
	}
	if ip := remoteIP(r.RemoteAddr); ip != nil && ip.IsPrivate() && !ip.IsLoopback() {
		return true
	}
	return false
}

func isNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if mode := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode"))); mode != "" {
		return mode == "navigate"
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

func isLocalHostname(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
	}
	if strings.HasSuffix(host, ".local") {
		return true
	}
	return !strings.Contains(host, ".")
}

func isLoopbackAddress(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func requestHostname(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(hostport, "[]")
}

func remoteIP(remoteAddr string) net.IP {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return nil
	}
	return net.ParseIP(host)
}

func urlHost(host, port string) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return host + ":" + port
	}
	return host
}

func (h *Handler) newReverseProxy() *httputil.ReverseProxy {
	transport := h.newTransport()
	return &httputil.ReverseProxy{
		Rewrite:        h.rewrite,
		Transport:      transport,
		FlushInterval:  -1,
		ModifyResponse: h.modifyResponse,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			var schemeErr *redirectSchemeError
			if errors.As(err, &schemeErr) {
				h.logger.Printf("%s %v", requestID(r), schemeErr)
				writeError(w, requestID(r), http.StatusBadGateway, schemeErr.userMessage())
				return
			}
			h.logger.Printf("%s upstream error: %v", requestID(r), err)
			writeError(w, requestID(r), http.StatusBadGateway, "Upstream request failed")
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
}

func (h *Handler) rewrite(pr *httputil.ProxyRequest) {
	pr.Out.URL.Scheme = h.target.Scheme
	pr.Out.URL.Host = h.target.Host
	pr.Out.URL.User = nil
	pr.Out.Host = h.target.Host

	pr.Out.Header.Del("Forwarded")
	for _, key := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		pr.Out.Header.Del(key)
	}
	// httputil.ReverseProxy already dropped the hop-by-hop headers and then
	// restored Connection/Upgrade for protocol switches; stripping them again
	// here would break WebSocket handshakes.
	pr.Out.Header.Del(privateClientIPHeader)
	pr.Out.Header.Del(privateEntryProto)

	client := clientIP(pr.In)
	proto := entryProto(pr.In)
	pr.Out.Header.Set("X-Forwarded-For", client)
	pr.Out.Header.Set("X-Forwarded-Host", pr.In.Host)
	pr.Out.Header.Set("X-Forwarded-Proto", proto)

	entryOrigin := proto + "://" + pr.In.Host
	targetOrigin := h.target.Scheme + "://" + h.target.Host
	if origin := pr.Out.Header.Get("Origin"); origin != "" && sameOrigin(origin, entryOrigin) {
		pr.Out.Header.Set("Origin", targetOrigin)
	}
	if referer := pr.Out.Header.Get("Referer"); referer != "" {
		if u, err := url.Parse(referer); err == nil && u.Scheme != "" && u.Host != "" && strings.EqualFold(u.Scheme, proto) && strings.EqualFold(u.Host, pr.In.Host) {
			u.Scheme = h.target.Scheme
			u.Host = h.target.Host
			pr.Out.Header.Set("Referer", u.String())
		}
	}
}

func (h *Handler) newTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: h.cfg.Timeouts.DialDuration(), KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           h.guardDial(dialer),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       h.cfg.Timeouts.IdleDuration(),
		TLSHandshakeTimeout:   h.cfg.Timeouts.TLSHandshakeDuration(),
		ResponseHeaderTimeout: h.cfg.Timeouts.ResponseHeaderDuration(),
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: h.cfg.TLS.SkipVerify}, // #nosec G402 - explicit per-app opt-in.
	}
}

func (h *Handler) guardDial(dialer *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	h.guard.Dialer = dialer
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := h.guard.DialContext(ctx, network, address)
		if err != nil {
			var re *guard.ResolveError
			if errors.As(err, &re) {
				h.logger.Printf("%s target resolve failed: %v", requestIDFrom(ctx), err)
			} else {
				h.logger.Printf("%s target dial failed: %v", requestIDFrom(ctx), err)
			}
		}
		return conn, err
	}
}

func (h *Handler) modifyResponse(resp *http.Response) error {
	if resp.Request != nil {
		if id := requestID(resp.Request); id != "" {
			resp.Header.Set("X-Request-Id", id)
		}
	}
	if err := h.rewriteLocation(resp); err != nil {
		return err
	}
	h.rewriteCookies(resp)
	for _, key := range []string{
		"Strict-Transport-Security",
		"Alt-Svc",
		"Public-Key-Pins",
		"Public-Key-Pins-Report-Only",
	} {
		resp.Header.Del(key)
	}
	return nil
}

// redirectSchemeError is returned when the target redirects to its own host
// on the other scheme, e.g. an http target that insists on https. Passing that
// absolute Location through would send the browser to the target host (often a
// loopback address), leaving the proxy, so the user gets a fix-it page instead.
type redirectSchemeError struct {
	from string
	to   string
}

func (e *redirectSchemeError) Error() string {
	return "target redirects " + e.from + " -> " + e.to
}

func (e *redirectSchemeError) userMessage() string {
	if strings.EqualFold(strings.SplitN(e.to, "://", 2)[0], "https") {
		return "目标要求 HTTPS：请把此应用的目标地址改为 " + e.to + " 后重新保存；自签证书请勾选“跳过 HTTPS 证书校验”。"
	}
	return "目标跳转到了 " + e.to + "，与当前目标 " + e.from + " 的协议不一致，请检查目标地址。"
}

func (h *Handler) rewriteLocation(resp *http.Response) error {
	location := resp.Header.Get("Location")
	if location == "" {
		return nil
	}
	u, err := url.Parse(location)
	if err != nil {
		return nil
	}
	if u.Host == "" {
		return nil
	}
	scheme := u.Scheme
	if scheme == "" {
		scheme = h.target.Scheme
	}
	if !strings.EqualFold(scheme, h.target.Scheme) {
		if (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")) && sameHostName(u, h.target) {
			return &redirectSchemeError{
				from: h.target.Scheme + "://" + h.target.Host,
				to:   strings.ToLower(scheme) + "://" + u.Host,
			}
		}
		return nil
	}
	if !sameTargetOrigin(u, h.target, scheme) {
		return nil
	}
	clean := u.Path
	if clean == "" {
		clean = "/"
	}
	u.Scheme = ""
	u.Host = ""
	u.User = nil
	u.Path = h.prefix + clean
	u.RawPath = ""
	resp.Header.Set("Location", u.String())
	return nil
}

func sameHostName(u, target *url.URL) bool {
	return strings.EqualFold(u.Hostname(), target.Hostname())
}

func sameTargetOrigin(u, target *url.URL, scheme string) bool {
	if strings.EqualFold(u.Host, target.Host) {
		return true
	}
	if !sameHostName(u, target) {
		return false
	}
	return schemePort(scheme, u.Port()) == schemePort(target.Scheme, target.Port())
}

func schemePort(scheme, port string) string {
	if port != "" {
		return port
	}
	if strings.EqualFold(scheme, "https") {
		return "443"
	}
	return "80"
}

func (h *Handler) rewriteCookies(resp *http.Response) {
	values := resp.Header.Values("Set-Cookie")
	if len(values) == 0 {
		return
	}
	resp.Header.Del("Set-Cookie")
	for _, raw := range values {
		cookie, err := http.ParseSetCookie(raw)
		if err != nil {
			resp.Header.Add("Set-Cookie", raw)
			continue
		}
		cookie.Domain = ""
		cookie.Path = h.cookiePath(cookie.Path)
		resp.Header.Add("Set-Cookie", cookie.String())
	}
}

func (h *Handler) cookiePath(p string) string {
	if p == "" || p == "/" {
		return h.prefix + "/"
	}
	if p == h.prefix || strings.HasPrefix(p, h.prefix+"/") {
		return p
	}
	if strings.HasPrefix(p, "/") {
		return h.prefix + p
	}
	return h.prefix + "/"
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get(privateClientIPHeader); v != "" {
		return v
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func entryProto(r *http.Request) string {
	if v := r.Header.Get(privateEntryProto); v == "http" || v == "https" {
		return v
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func targetPort(u *url.URL) int {
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			return n
		}
	}
	if strings.EqualFold(u.Scheme, "https") {
		return 443
	}
	return 80
}

func sameOrigin(raw, origin string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	o, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, o.Scheme) && strings.EqualFold(u.Host, o.Host)
}

func newRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func requestID(r *http.Request) string { return requestIDFrom(r.Context()) }

func requestIDFrom(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey).(string); ok {
		return v
	}
	return ""
}

func writeError(w http.ResponseWriter, id string, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Request-Id", id)
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html><html><head><meta charset=\"utf-8\"><title>%d</title></head><body><h1>%d</h1><p>%s</p><p>X-Request-Id: %s</p></body></html>", status, status, html.EscapeString(message), html.EscapeString(id))
}

type responseWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
	wrote  bool
}

func (w *responseWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *responseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijacking not supported")
	}
	return h.Hijack()
}

func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
