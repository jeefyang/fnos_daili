// Package manager implements the daili.manager service: target inventory,
// package generation, appcenter-cli lifecycle, and the embedded web UI.
package manager

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/jeefyang/fnos_daili/internal/cli"
	"github.com/jeefyang/fnos_daili/internal/dnsx"
	"github.com/jeefyang/fnos_daili/internal/icon"
	"github.com/jeefyang/fnos_daili/internal/spec"
	"github.com/jeefyang/fnos_daili/internal/state"
)

// Config wires the manager to its environment.
type Config struct {
	DataDir     string
	DeskDir     string
	Version     string
	Platform    string
	CLIPath     string
	ProxyBinary []byte
	Icon64      []byte
	Icon256     []byte
	Logger      *log.Logger
	Now         func() time.Time
	PollEvery   time.Duration
	// IconLibraryBase overrides the public icon library endpoint; empty means
	// iconlib.DefaultBase. Tests point it at an httptest server.
	IconLibraryBase string
	// InstallRoots overrides where installed apps live; empty means the real
	// fnOS layout (/vol*/@appcenter and /var/apps). Tests point it at a temp dir.
	InstallRoots []string
	// FileRoots overrides the folders the NAS icon browser may list; empty
	// means the mounted volumes (/vol1, /vol2, ...). Tests point it at a temp dir.
	FileRoots []string
	// LocalIPs overrides the host's own address list used to recognize
	// self-targets; empty means the live interfaces. Tests set it.
	LocalIPs []string
}

// Service owns state, operations, and the CLI client.
type Service struct {
	cfg     Config
	store   state.Store
	cli     *cli.Client
	logger  *log.Logger
	logPath string
	token   string

	mu        sync.Mutex
	opMu      sync.Mutex
	st        state.State
	unmanaged []UnmanagedApp
	running   map[string]bool
	ops       map[string]string
	done      map[string]state.Operation
	batches   map[string]*batchRun
}

// UnmanagedApp is an installed app that is not in state but has a package dir.
type UnmanagedApp struct {
	AppName     string "json:\"appname\""
	DisplayName string "json:\"display_name\""
	Version     string "json:\"version\""
	Status      string "json:\"status\""
}

// AuthInput carries a plaintext password on create/update. It is never stored.
// PasswordHash is only used when re-importing an export file, which already
// holds a bcrypt hash; it must have cost 12.
type AuthInput struct {
	Username     string "json:\"username\""
	Password     string "json:\"password\""
	PasswordHash string "json:\"password_hash,omitempty\""
}

// SpecInput is the API's editable portion of a target.
type SpecInput struct {
	AppName       string     "json:\"appname\""
	DisplayName   string     "json:\"display_name\""
	Description   string     "json:\"description\""
	Version       string     "json:\"version\""
	TargetURL     string     "json:\"target_url\""
	Mode          string     "json:\"mode\""
	EntryTitle    string     "json:\"entry_title\""
	Path          string     "json:\"path\""
	UIType        string     "json:\"ui_type\""
	AllUsers      bool       "json:\"all_users\""
	NoDisplay     bool       "json:\"no_display\""
	FileTypes     []string   "json:\"file_types\""
	InstallVolume string     "json:\"install_volume\""
	SkipTLSVerify bool       "json:\"skip_tls_verify\""
	AllowLoopback bool       "json:\"allow_loopback\""
	LanDirect     bool       "json:\"lan_direct\""
	DNSServer     string     "json:\"dns_server,omitempty\""
	BasicAuth     *AuthInput "json:\"basic_auth,omitempty\""
	IconData      string     "json:\"icon_data,omitempty\""
	RemoveIcon    bool       "json:\"remove_icon,omitempty\""
	// Icon accepts a base64 data URL or an absolute path on the NAS; the path
	// form exists for hand-written and exported import files.
	Icon string "json:\"icon,omitempty\""
	// Port is only read while importing a backup: the restore keeps the original
	// entry port when it is still free, so entry URLs survive a restore.
	Port int "json:\"port,omitempty\""
}

// AuthView never contains a password or hash.
type AuthView struct {
	Username    string "json:\"username\""
	HasPassword bool   "json:\"has_password\""
}

// SpecView is the API-safe projection of spec.ProxySpec.
type SpecView struct {
	ID            string    "json:\"id\""
	AppName       string    "json:\"appname\""
	DisplayName   string    "json:\"display_name\""
	Description   string    "json:\"description\""
	Version       string    "json:\"version\""
	TargetURL     string    "json:\"target_url\""
	Mode          string    "json:\"mode\""
	EntryTitle    string    "json:\"entry_title\""
	Path          string    "json:\"path\""
	UIType        string    "json:\"ui_type\""
	Port          int       "json:\"port\""
	AllUsers      bool      "json:\"all_users\""
	NoDisplay     bool      "json:\"no_display\""
	FileTypes     []string  "json:\"file_types\""
	InstallVolume string    "json:\"install_volume\""
	SkipTLSVerify bool      "json:\"skip_tls_verify\""
	AllowLoopback bool      "json:\"allow_loopback\""
	LanDirect     bool      "json:\"lan_direct\""
	DNSServer     string    "json:\"dns_server,omitempty\""
	BasicAuth     *AuthView "json:\"basic_auth,omitempty\""
	HasIcon       bool      "json:\"has_icon\""
}

// TargetView is one list row.
type TargetView struct {
	Spec    SpecView      "json:\"spec\""
	Runtime state.Runtime "json:\"runtime\""
	Notice  string        "json:\"notice,omitempty\""
}

// ListResult is GET /api/targets.
type ListResult struct {
	Targets   []TargetView   "json:\"targets\""
	Unmanaged []UnmanagedApp "json:\"unmanaged\""
	CLIError  string         "json:\"cli_error,omitempty\""
}

// New loads state and prepares the data directory. It does not call the CLI.
func New(cfg Config) (*Service, error) {
	if cfg.DataDir == "" {
		return nil, errors.New("manager: DataDir is required")
	}
	if cfg.Version == "" {
		cfg.Version = "1.0.0"
	}
	if cfg.Platform == "" {
		cfg.Platform = "x86"
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = log.New(io.Discard, "", 0)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	for _, d := range []string{"packages", "build", "logs"} {
		if err := os.MkdirAll(filepath.Join(cfg.DataDir, d), 0o755); err != nil {
			return nil, err
		}
	}
	store := state.Store{Path: filepath.Join(cfg.DataDir, "state.json")}
	st, warning, err := store.Load()
	if err != nil {
		return nil, err
	}
	if warning != "" {
		cfg.Logger.Printf("state: %s", warning)
	}
	token, err := loadOrCreateToken(filepath.Join(cfg.DataDir, "csrf.token"))
	if err != nil {
		return nil, err
	}
	client := cli.New(cfg.CLIPath)
	if cfg.PollEvery > 0 {
		client.PollEvery = cfg.PollEvery
	}
	return &Service{
		cfg:     cfg,
		store:   store,
		cli:     client,
		logger:  cfg.Logger,
		logPath: filepath.Join(cfg.DataDir, "manager.log"),
		token:   token,
		st:      st,
		running: map[string]bool{},
		ops:     map[string]string{},
		done:    map[string]state.Operation{},
		batches: map[string]*batchRun{},
	}, nil
}

// Token returns the CSRF token embedded into the page.
func (s *Service) Token() string { return s.token }

// DataDir returns the manager data directory.
func (s *Service) DataDir() string { return s.cfg.DataDir }

// Reconcile refreshes runtime state from appcenter-cli at startup.
func (s *Service) Reconcile(ctx context.Context) { s.reconcile(ctx, true) }

// CLIPath returns the located appcenter-cli path, if any.
func (s *Service) CLIPath() string { return s.cli.Path }

func (s *Service) now() time.Time { return s.cfg.Now().UTC() }

func (s *Service) saveLocked() error { return s.store.Save(s.st) }

func (s *Service) findLocked(id string) *state.Target {
	for i := range s.st.Targets {
		if s.st.Targets[i].Spec.ID == id {
			return &s.st.Targets[i]
		}
	}
	return nil
}

func (s *Service) byAppLocked(appname string) *state.Target {
	for i := range s.st.Targets {
		if s.st.Targets[i].Spec.AppName == appname {
			return &s.st.Targets[i]
		}
	}
	return nil
}

var (
	errNotFound = errors.New("target not found")
	errConflict = errors.New("operation already running")
)

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

var hexTokenRE = regexp.MustCompile("^[0-9a-f]{64}$")

func loadOrCreateToken(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		t := strings.TrimSpace(string(b))
		if hexTokenRE.MatchString(t) {
			_ = os.Chmod(path, 0o600)
			return t, nil
		}
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	t := hex.EncodeToString(b[:])
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(t+"\n"), 0o600); err != nil {
		return "", err
	}
	return t, nil
}

// Create validates and stores a new draft target.
func (s *Service) Create(in SpecInput) (TargetView, error) {
	notice := s.normalizeTargetInput(&in)
	sp, err := s.specFromInput(in, nil, s.Settings().DNSServer)
	if err != nil {
		return TargetView{}, err
	}
	set, hasIcon, err := iconFromInput(in)
	if err != nil {
		return TargetView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byAppLocked(sp.AppName) != nil {
		return TargetView{}, &spec.Error{Field: "appname", Message: "already exists"}
	}
	sp.ID = newID()
	port, err := s.allocatePortLocked()
	if err != nil {
		return TargetView{}, err
	}
	sp.Port = port
	now := s.now()
	t := state.Target{
		Spec: sp,
		Runtime: state.Runtime{
			State:     state.StateDraft,
			CreatedAt: now,
			UpdatedAt: now,
		},
	}
	if hasIcon {
		t.CustomIcon64 = set.Icon64
		t.CustomIcon256 = set.Icon256
	}
	s.st.Targets = append(s.st.Targets, t)
	if err := s.saveLocked(); err != nil {
		return TargetView{}, err
	}
	out := viewOf(t)
	out.Notice = notice
	return out, nil
}

// Update replaces the editable spec. appname is immutable.
func (s *Service) Update(id string, in SpecInput) (TargetView, error) {
	notice := s.normalizeTargetInput(&in)
	set, hasIcon, err := iconFromInput(in)
	if err != nil {
		return TargetView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.findLocked(id)
	if t == nil {
		return TargetView{}, errNotFound
	}
	if in.AppName != "" && in.AppName != t.Spec.AppName {
		return TargetView{}, &spec.Error{Field: "appname", Message: "cannot be changed after creation"}
	}
	in.AppName = t.Spec.AppName
	defaultDNS := ""
	if s.st.Settings != nil {
		defaultDNS = s.st.Settings.DNSServer
	}
	sp, err := s.specFromInput(in, t.Spec.BasicAuth, defaultDNS)
	if err != nil {
		return TargetView{}, err
	}
	sp.ID = t.Spec.ID
	sp.Port = t.Spec.Port
	old := t.Spec
	t.Spec = sp
	iconChanged := false
	if hasIcon {
		if in.RemoveIcon {
			iconChanged = len(t.CustomIcon64) > 0 || len(t.CustomIcon256) > 0
			t.CustomIcon64 = nil
			t.CustomIcon256 = nil
		} else {
			iconChanged = !bytes.Equal(t.CustomIcon64, set.Icon64) || !bytes.Equal(t.CustomIcon256, set.Icon256)
			t.CustomIcon64 = set.Icon64
			t.CustomIcon256 = set.Icon256
		}
	}
	if isInstalledState(t.Runtime.State) && (!sameInstallInput(old, sp) || iconChanged) {
		t.Runtime.NeedsReapply = true
	}
	t.Runtime.UpdatedAt = s.now()
	if err := s.saveLocked(); err != nil {
		return TargetView{}, err
	}
	out := viewOf(*t)
	out.Notice = notice
	return out, nil
}

// allocatePortLocked picks the lowest free port in the proxy range. The bind
// test catches listeners that are not in state.json (for example a manually
// installed package).
func (s *Service) allocatePortLocked() (int, error) { return s.allocatePortPreferLocked(0) }

// allocatePortPreferLocked returns prefer when it is inside the proxy range and
// nobody is listening on it, and otherwise falls back to the lowest free port.
// A restore uses prefer to keep the original entry port.
func (s *Service) allocatePortPreferLocked(prefer int) (int, error) {
	used := map[int]bool{}
	for _, t := range s.st.Targets {
		used[t.Spec.Port] = true
	}
	free := func(p int) bool {
		if p < spec.PortMin || p > spec.PortMax || used[p] {
			return false
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", p))
		if err != nil {
			return false
		}
		_ = ln.Close()
		return true
	}
	if prefer > 0 && free(prefer) {
		return prefer, nil
	}
	for p := spec.PortMin; p <= spec.PortMax; p++ {
		if free(p) {
			return p, nil
		}
	}
	return 0, &spec.Error{Field: "port", Message: fmt.Sprintf("no free port in %d-%d", spec.PortMin, spec.PortMax)}
}

func (s *Service) specFromInput(in SpecInput, existingAuth *spec.BasicAuth, defaultDNS string) (spec.ProxySpec, error) {
	sp := spec.ProxySpec{
		AppName:       strings.TrimSpace(in.AppName),
		DisplayName:   strings.TrimSpace(in.DisplayName),
		Description:   strings.TrimSpace(in.Description),
		Version:       strings.TrimSpace(in.Version),
		TargetURL:     strings.TrimSpace(in.TargetURL),
		Mode:          strings.TrimSpace(in.Mode),
		EntryTitle:    strings.TrimSpace(in.EntryTitle),
		Path:          strings.TrimSpace(in.Path),
		UIType:        strings.TrimSpace(in.UIType),
		AllUsers:      in.AllUsers,
		NoDisplay:     in.NoDisplay,
		FileTypes:     in.FileTypes,
		InstallVolume: strings.TrimSpace(in.InstallVolume),
		SkipTLSVerify: in.SkipTLSVerify,
		AllowLoopback: in.AllowLoopback,
		LanDirect:     in.LanDirect,
		DNSServer:     strings.TrimSpace(in.DNSServer),
	}
	if sp.InstallVolume == "" {
		sp.InstallVolume = "1"
	}
	if sp.DNSServer == "" {
		sp.DNSServer = defaultDNS
	}
	if in.BasicAuth != nil && strings.TrimSpace(in.BasicAuth.Username) != "" {
		username := strings.TrimSpace(in.BasicAuth.Username)
		if len(username) > 64 {
			return sp, &spec.Error{Field: "basic_auth", Message: "username must be 1-64 bytes"}
		}
		if in.BasicAuth.Password == "" {
			switch {
			case in.BasicAuth.PasswordHash != "":
				if err := validBcryptHash(in.BasicAuth.PasswordHash); err != nil {
					return sp, &spec.Error{Field: "basic_auth", Message: err.Error()}
				}
				sp.BasicAuth = &spec.BasicAuth{Username: username, PasswordHash: in.BasicAuth.PasswordHash}
			case existingAuth != nil && existingAuth.Username == username:
				sp.BasicAuth = &spec.BasicAuth{Username: username, PasswordHash: existingAuth.PasswordHash}
			default:
				return sp, &spec.Error{Field: "basic_auth", Message: "password is required"}
			}
		} else {
			if len(in.BasicAuth.Password) < 8 || len(in.BasicAuth.Password) > 72 {
				return sp, &spec.Error{Field: "basic_auth", Message: "password must be 8-72 bytes"}
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(in.BasicAuth.Password), 12)
			if err != nil {
				return sp, err
			}
			sp.BasicAuth = &spec.BasicAuth{Username: username, PasswordHash: string(hash)}
		}
	}
	sp, err := spec.NormalizeProxySpec(sp)
	if err != nil {
		return sp, err
	}
	if sp.Mode == string(spec.ModeReverse) {
		if _, host, _, err := targetParts(sp.TargetURL); err == nil && isLoopbackHost(host) && !sp.AllowLoopback {
			return sp, &spec.Error{Field: "target_url", Message: "本机目标需要勾选“允许本机目标”"}
		}
	}
	return sp, nil
}

// iconFromInput decodes the optional image from the browser or an import file.
// remove_icon, icon_data and icon are mutually exclusive; a successful decode
// always returns a complete 64/256 pair.
func iconFromInput(in SpecInput) (icon.Set, bool, error) {
	var zero icon.Set
	sources := 0
	for _, v := range []string{in.IconData, in.Icon} {
		if strings.TrimSpace(v) != "" {
			sources++
		}
	}
	if in.RemoveIcon && sources > 0 {
		return zero, false, &spec.Error{Field: "icon", Message: "icon_data and remove_icon cannot be used together"}
	}
	if sources > 1 {
		return zero, false, &spec.Error{Field: "icon", Message: "icon_data and icon cannot be used together"}
	}
	if in.RemoveIcon {
		return zero, true, nil
	}
	if sources == 0 {
		return zero, false, nil
	}
	raw, local, err := decodeIconInput(in)
	if err != nil {
		return zero, false, &spec.Error{Field: "icon", Message: err.Error()}
	}
	var set icon.Set
	if local {
		set, err = icon.NormalizeLocal(raw)
	} else {
		set, err = icon.Normalize(raw)
	}
	if err != nil {
		return zero, false, &spec.Error{Field: "icon", Message: err.Error()}
	}
	return set, true, nil
}

// decodeIconInput accepts either an inline data URL or an absolute path to an
// image on the NAS, so exported files and hand-written imports both work. The
// bool is true when the bytes came from a local path.
func decodeIconInput(in SpecInput) ([]byte, bool, error) {
	if strings.TrimSpace(in.IconData) != "" {
		data, err := decodeIconDataURL(in.IconData)
		return data, false, err
	}
	ref := strings.TrimSpace(in.Icon)
	if strings.HasPrefix(ref, "data:") {
		data, err := decodeIconDataURL(ref)
		return data, false, err
	}
	path := strings.TrimPrefix(ref, "file://")
	if !filepath.IsAbs(path) {
		return nil, false, fmt.Errorf("图标路径必须是 NAS 上的绝对路径（例如 /vol1/1000/icons/app.png）")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, fmt.Errorf("无法读取图标文件：%w", err)
	}
	defer f.Close()
	// One byte over the limit lets us tell "too large" from "exactly at the
	// limit" without loading the whole file.
	data, err := io.ReadAll(io.LimitReader(f, icon.MaxLocalBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("无法读取图标文件：%w", err)
	}
	if len(data) > icon.MaxLocalBytes {
		return nil, false, fmt.Errorf("图标文件超过 20MiB")
	}
	return data, true, nil
}

func validBcryptHash(hash string) error {
	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		return errors.New("password_hash is not a bcrypt hash")
	}
	if cost != 12 {
		return fmt.Errorf("password_hash must use bcrypt cost 12 (got %d)", cost)
	}
	return nil
}

func decodeIconDataURL(s string) ([]byte, error) {
	if len(s) > 4<<20 {
		return nil, fmt.Errorf("icon data is too large")
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return nil, fmt.Errorf("icon must be a base64 data URL")
	}
	meta := s[:comma]
	if !strings.HasPrefix(meta, "data:image/") || !strings.Contains(meta, ";base64") {
		return nil, fmt.Errorf("icon must be a base64 data URL")
	}
	data, err := base64.StdEncoding.DecodeString(s[comma+1:])
	if err != nil {
		return nil, fmt.Errorf("icon is not valid base64: %w", err)
	}
	return data, nil
}

func sameInstallInput(a, b spec.ProxySpec) bool {
	return a.AppName == b.AppName && a.DisplayName == b.DisplayName &&
		a.Description == b.Description && a.Version == b.Version &&
		a.TargetURL == b.TargetURL && a.Mode == b.Mode && a.EntryTitle == b.EntryTitle && a.Path == b.Path &&
		a.UIType == b.UIType && a.AllUsers == b.AllUsers && a.NoDisplay == b.NoDisplay &&
		a.InstallVolume == b.InstallVolume && a.SkipTLSVerify == b.SkipTLSVerify &&
		a.AllowLoopback == b.AllowLoopback && a.LanDirect == b.LanDirect && sameAuth(a.BasicAuth, b.BasicAuth)
}

func sameAuth(a, b *spec.BasicAuth) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Username == b.Username && a.PasswordHash == b.PasswordHash
}

func isInstalledState(st string) bool {
	switch st {
	case state.StateRunning, state.StateInstalledNotRunning, state.StateMissing,
		state.StateFailed, state.StateBroken, state.StateUninstallFailed:
		return true
	}
	return false
}

// Get returns one target.
func (s *Service) Get(id string) (TargetView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.findLocked(id)
	if t == nil {
		return TargetView{}, false
	}
	return viewOf(*t), true
}

// List returns all targets plus unmanaged apps.
func (s *Service) List() ListResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := ListResult{Targets: make([]TargetView, 0, len(s.st.Targets)), Unmanaged: append([]UnmanagedApp(nil), s.unmanaged...)}
	for _, t := range s.st.Targets {
		out.Targets = append(out.Targets, viewOf(t))
	}
	return out
}

func viewOf(t state.Target) TargetView {
	sp := SpecView{
		ID: t.Spec.ID, AppName: t.Spec.AppName, DisplayName: t.Spec.DisplayName,
		Description: t.Spec.Description, Version: t.Spec.Version, TargetURL: t.Spec.TargetURL,
		Mode: t.Spec.Mode, EntryTitle: t.Spec.EntryTitle, Path: t.Spec.Path, UIType: t.Spec.UIType,
		Port: t.Spec.Port, AllUsers: t.Spec.AllUsers, NoDisplay: t.Spec.NoDisplay, FileTypes: t.Spec.FileTypes,
		InstallVolume: t.Spec.InstallVolume, SkipTLSVerify: t.Spec.SkipTLSVerify,
		AllowLoopback: t.Spec.AllowLoopback, LanDirect: t.Spec.LanDirect, DNSServer: t.Spec.DNSServer,
		HasIcon: len(t.CustomIcon256) > 0,
	}
	if t.Spec.BasicAuth != nil {
		sp.BasicAuth = &AuthView{Username: t.Spec.BasicAuth.Username, HasPassword: t.Spec.BasicAuth.PasswordHash != ""}
	}
	if sp.FileTypes == nil {
		sp.FileTypes = []string{}
	}
	return TargetView{Spec: sp, Runtime: t.Runtime}
}

// Settings returns manager-wide defaults for newly suggested appnames.
func (s *Service) Settings() state.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Settings == nil {
		return *state.DefaultSettings()
	}
	return *s.st.Settings
}

// SaveSettings validates and persists appname affixes. It never rewrites an
// existing target: those appnames are already locked.
func (s *Service) SaveSettings(in state.Settings) (state.Settings, error) {
	out, err := normalizeSettings(in)
	if err != nil {
		return state.Settings{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Settings = &out
	if err := s.saveLocked(); err != nil {
		return state.Settings{}, err
	}
	return out, nil
}

func normalizeSettings(in state.Settings) (state.Settings, error) {
	prefix := strings.TrimSpace(in.AppNamePrefix)
	suffix := strings.TrimSpace(in.AppNameSuffix)
	if prefix != in.AppNamePrefix || suffix != in.AppNameSuffix {
		return state.Settings{}, &spec.Error{Field: "settings", Message: "prefix/suffix must not have leading or trailing whitespace"}
	}
	if err := checkAppNameAffix("appname_prefix", prefix, true); err != nil {
		return state.Settings{}, err
	}
	if err := checkAppNameAffix("appname_suffix", suffix, false); err != nil {
		return state.Settings{}, err
	}
	if len(prefix)+len(suffix) > 24 {
		return state.Settings{}, &spec.Error{Field: "settings", Message: "prefix and suffix may use at most 24 bytes together"}
	}
	if err := spec.ValidateAppName(prefix + "app" + suffix); err != nil {
		return state.Settings{}, &spec.Error{Field: "settings", Message: "prefix and suffix do not form a valid appname: " + err.Error()}
	}
	dnsServer := strings.TrimSpace(in.DNSServer)
	if dnsServer != in.DNSServer {
		return state.Settings{}, &spec.Error{Field: "dns_server", Message: "must not have leading or trailing whitespace"}
	}
	if err := dnsx.Validate(dnsServer); err != nil {
		return state.Settings{}, &spec.Error{Field: "dns_server", Message: err.Error()}
	}
	return state.Settings{AppNamePrefix: prefix, AppNameSuffix: suffix, DNSServer: dnsServer}, nil
}

func checkAppNameAffix(field, value string, firstMustBeAlnum bool) error {
	if len(value) > 16 {
		return &spec.Error{Field: field, Message: "must be at most 16 bytes"}
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !isAffixByte(c) {
			return &spec.Error{Field: field, Message: "only ASCII letters, digits, dot, underscore and hyphen are allowed"}
		}
	}
	if firstMustBeAlnum && value != "" && !isAffixAlnum(value[0]) {
		return &spec.Error{Field: field, Message: "must start with a letter or digit"}
	}
	return nil
}

func isAffixAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isAffixByte(c byte) bool {
	return isAffixAlnum(c) || c == '.' || c == '_' || c == '-'
}

func (s *Service) AppNameCheck(ctx context.Context, name string) (bool, string) {
	if err := spec.ValidateAppName(name); err != nil {
		return false, err.Error()
	}
	s.mu.Lock()
	if s.byAppLocked(name) != nil {
		s.mu.Unlock()
		return false, "appname 已在托管台中"
	}
	s.mu.Unlock()
	if s.cli.Path == "" {
		return true, ""
	}
	app, err := s.cli.Find(ctx, name)
	if err != nil {
		return true, "无法确认是否已安装：" + err.Error()
	}
	if app != nil {
		return false, "系统里已有同名应用"
	}
	return true, ""
}

// VolumeInfo returns the default volume and the volumes visible on this host.
func (s *Service) VolumeInfo(ctx context.Context) (string, []string) {
	def := s.cli.DefaultVolume(ctx)
	seen := map[string]bool{def: true}
	out := []string{def}
	entries, _ := os.ReadDir("/")
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "vol") || len(e.Name()) <= 3 {
			continue
		}
		n := strings.TrimPrefix(e.Name(), "vol")
		if _, err := parseDigits(n); err != nil {
			continue
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return def, out
}

func parseDigits(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty")
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int(r-'0')
	}
	return n, nil
}
