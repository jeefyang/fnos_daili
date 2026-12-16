package manager

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jeefyang/fnos_daili/internal/guard"
)

const httpsProbeTimeout = 3 * time.Second

// detectTargetHTTPS reports whether an http target insists on HTTPS. It sends
// one plain HTTP GET without following redirects: a 3xx to https on the same
// host means the app should be pointed at https. When plain HTTP gets no
// usable response but the port completes a TLS handshake, the target is
// TLS-only and the same suggestion applies.
func detectTargetHTTPS(ctx context.Context, g *guard.Guard, u *url.URL, port int) (string, bool) {
	host := u.Hostname()
	probeCtx, cancel := context.WithTimeout(ctx, httpsProbeTimeout)
	defer cancel()
	probeURL := (&url.URL{Scheme: "http", Host: u.Host, Path: "/"}).String()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Accept", "text/html")
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           g.DialContext,
			DisableKeepAlives:     true,
			ResponseHeaderTimeout: httpsProbeTimeout,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			if resolved, perr := resp.Request.URL.Parse(resp.Header.Get("Location")); perr == nil &&
				strings.EqualFold(resolved.Scheme, "https") && strings.EqualFold(resolved.Hostname(), host) {
				return "https://" + resolved.Host, true
			}
			return "", false
		}
		// Plain HTTP servers answer normal requests; a 400 to a well-formed
		// GET / usually means the port speaks TLS (Go and nginx both reply
		// "HTTP request sent to an HTTPS port"), so still try the handshake.
		if resp.StatusCode != http.StatusBadRequest {
			return "", false
		}
	}

	// Plain HTTP got no usable response; a port that answers a TLS handshake is
	// almost certainly HTTPS-only. Self-signed certificates are common here, so
	// the probe does not verify (it sends no data).
	dialCtx, dialCancel := context.WithTimeout(ctx, httpsProbeTimeout)
	defer dialCancel()
	conn, err := g.DialContext(dialCtx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return "", false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(httpsProbeTimeout))
	tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true, ServerName: host}) // #nosec G402 - probe only, no data sent.
	if err := tc.HandshakeContext(ctx); err != nil {
		return "", false
	}
	return "https://" + u.Host, true
}
