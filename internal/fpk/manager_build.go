package fpk

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jeefyang/fnos_daili/internal/spec"
)

func buildManagerAppTGZ(opts ManagerOptions) ([]byte, error) {
	uiBytes, err := buildManagerUIConfig()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, dir := range []string{"ui/", "ui/images/", "bin/"} {
		if err := writeDir(tw, dir); err != nil {
			return nil, err
		}
	}
	if err := writeFile(tw, "bin/manager", 0o755, opts.ManagerBinary); err != nil {
		return nil, err
	}
	if err := writeFile(tw, "bin/proxy", 0o755, opts.ProxyBinary); err != nil {
		return nil, err
	}
	if err := writeFile(tw, "ui/config", 0o644, uiBytes); err != nil {
		return nil, err
	}
	if err := writeFile(tw, "ui/images/icon_64.png", 0o644, opts.Icon64); err != nil {
		return nil, err
	}
	if err := writeFile(tw, "ui/images/icon_256.png", 0o644, opts.Icon256); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildManagerUIConfig() ([]byte, error) {
	entryName := spec.ManagerAppName + ".main"
	cfg := uiConfig{URL: map[string]uiEntry{
		entryName: {
			Title:     "代理打包器",
			Icon:      "images/icon_{0}.png",
			Type:      "iframe",
			Protocol:  "http",
			Port:      "",
			URL:       "/cgi/ThirdParty/" + spec.ManagerAppName + "/index.cgi/",
			AllUsers:  false,
			NoDisplay: false,
		},
	}}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func buildManagerManifest(platform, version, notes, checksum string) string {
	desc := "生成并安装任意 ip:port 的飞牛代理应用"
	notes = strings.Join(strings.Fields(notes), " ")
	if notes != "" {
		// fnOS renders desc as HTML; <br> keeps each release summary on its own line.
		desc = notes + "<br>" + desc
	}
	lines := []string{
		"appname=" + spec.ManagerAppName,
		"version=" + version,
		"display_name=代理打包器",
		"desc=" + desc,
		"platform=" + platform,
		"source=thirdparty",
		"maintainer=fnos_daili",
		"distributor=fnos_daili",
		"os_min_version=0.9.0",
		"desktop_uidir=ui",
		"desktop_applaunchname=" + spec.ManagerAppName + ".main",
		"ctl_stop=true",
		"checkport=false",
		"checksum=" + checksum,
	}
	return strings.Join(lines, "\n") + "\n"
}

func managerMainScript() string {
	return fmt.Sprintf(`#!/bin/bash
set -u
APP="%s"
DESK="${TRIM_APPDEST:-/tmp/$APP}"
VAR="${TRIM_PKGVAR:-/tmp/$APP-var}"
PID="$VAR/manager.pid"
SOCK="$VAR/manager.sock"
LOG="$VAR/manager.log"

start() {
  mkdir -p "$VAR" || exit 1
  chmod 755 "$VAR"
  if [ -f "$PID" ] && kill -0 "$(cat "$PID")" 2>/dev/null; then
    [ -S "$SOCK" ] && exit 0
  fi
  rm -f "$SOCK" "$PID"
  nohup "$DESK/bin/manager" --mode serve --socket "$SOCK" >>"$LOG" 2>&1 &
  for _ in $(seq 1 50); do
    [ -S "$SOCK" ] && exit 0
    sleep 0.1
  done
  exit 1
}

stop() {
  if [ -f "$PID" ]; then
    kill "$(cat "$PID")" 2>/dev/null || true
    for _ in $(seq 1 50); do
      kill -0 "$(cat "$PID")" 2>/dev/null || break
      sleep 0.1
    done
    kill -9 "$(cat "$PID")" 2>/dev/null || true
    rm -f "$PID"
  fi
  rm -f "$SOCK"
  exit 0
}

status() {
  if [ -S "$SOCK" ]; then
    if [ -f "$PID" ] && ! kill -0 "$(cat "$PID")" 2>/dev/null; then
      rm -f "$PID"
      exit 3
    fi
    exit 0
  fi
  exit 3
}

case "${1:-}" in
  start) start ;;
  stop) stop ;;
  status) status ;;
  *) exit 1 ;;
esac
`, spec.ManagerAppName)
}

func managerInstallCallbackScript() string {
	return `#!/bin/bash
set -u
DESK="${TRIM_APPDEST:?}"
VAR="${TRIM_PKGVAR:?}"
mkdir -p "$DESK/ui" "$VAR"
cat >"$DESK/ui/index.cgi" <<CGI
#!/bin/bash
set -u
DESK="${TRIM_APPDEST:?}"
VAR="${TRIM_PKGVAR:?}"
SOCK="$VAR/manager.sock"
if [ ! -S "${VAR}/manager.sock" ]; then
  mkdir -p "$VAR"
  nohup "$DESK/bin/manager" --mode serve --socket "${VAR}/manager.sock" >>"$VAR/manager.log" 2>&1 &
  for _ in \$(seq 1 50); do
    [ -S "${VAR}/manager.sock" ] && break
    sleep 0.1
  done
fi
exec "$DESK/bin/manager" --mode cgi --socket "${VAR}/manager.sock"
CGI
chmod 755 "$DESK/ui/index.cgi"
exit 0
`
}
