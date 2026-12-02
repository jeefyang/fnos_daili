package manager

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jeefyang/fnos_daili/internal/spec"
	"github.com/jeefyang/fnos_daili/internal/target"
)

const loopbackDialTimeout = 1500 * time.Millisecond

// targetParts splits a normalized origin into the pieces the loopback checks
// need. The port is always resolved, including the scheme default.
func targetParts(norm string) (scheme, host string, port int, err error) {
	u, err := url.Parse(norm)
	if err != nil {
		return "", "", 0, err
	}
	scheme = strings.ToLower(u.Scheme)
	host = strings.ToLower(u.Hostname())
	port = 80
	if scheme == "https" {
		port = 443
	}
	if p := u.Port(); p != "" {
		port, err = strconv.Atoi(p)
		if err != nil {
			return "", "", 0, err
		}
	}
	return scheme, host, port, nil
}

// localIPs lists the host's own interface addresses (excluding loopback and
// unspecified). Config.LocalIPs overrides it in tests.
func (s *Service) localIPs() []netip.Addr {
	if len(s.cfg.LocalIPs) > 0 {
		out := make([]netip.Addr, 0, len(s.cfg.LocalIPs))
		for _, raw := range s.cfg.LocalIPs {
			if addr, err := netip.ParseAddr(strings.TrimSpace(raw)); err == nil {
				out = append(out, addr.Unmap())
			}
		}
		return out
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(ipnet.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsUnspecified() {
			continue
		}
		out = append(out, addr)
	}
	return out
}

func (s *Service) isLocalIP(host string) bool {
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, local := range s.localIPs() {
		if local == addr {
			return true
		}
	}
	return false
}

func dialReachable(host string, port int, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func loopbackFor(addr netip.Addr) string {
	if addr.Unmap().Is4() {
		return "127.0.0.1"
	}
	return "::1"
}

func originFor(scheme, host string, port int) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	defaultPort := 80
	if scheme == "https" {
		defaultPort = 443
	}
	if port == defaultPort {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + strconv.Itoa(port)
}

// normalizeTargetInput rewrites the two forms of self-target that a reverse
// proxy on this host should not dial verbatim:
//
//   - localhost/*.localhost aliases become 127.0.0.1 so the target does not
//     depend on the system resolver;
//   - the host's own LAN IP becomes loopback when the loopback port answers,
//     because a reverse proxy runs on the NAS and Docker/LAN hairpin can hang.
//
// It returns a short notice for the UI, or "" when nothing changed.
func (s *Service) normalizeTargetInput(in *SpecInput) string {
	norm, err := target.Normalize(in.TargetURL)
	if err != nil {
		return ""
	}
	scheme, host, port, err := targetParts(norm)
	if err != nil {
		return ""
	}
	// localhost is kept as entered: the system resolver may prefer ::1 or
	// 127.0.0.1, and forcing one can break an IPv6-only service. It is still
	// classified as loopback for validation and the allow-loopback switch.
	if scheme != "http" {
		return ""
	}
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = string(spec.ModeReverse)
	}
	if mode != string(spec.ModeReverse) {
		return ""
	}
	if isLoopbackHost(host) {
		return ""
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if !s.isLocalIP(host) {
		return ""
	}
	lb := loopbackFor(addr)
	if !dialReachable(lb, port, loopbackDialTimeout) {
		return ""
	}
	in.TargetURL = originFor(scheme, lb, port)
	in.AllowLoopback = true
	return "目标是 NAS 本机 LAN 地址，已自动改用回环地址"
}
