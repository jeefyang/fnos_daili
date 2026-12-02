package manager

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// maxNASEntries caps one directory listing so a huge folder cannot stall the
// picker. Entries are sorted before the cut.
const maxNASEntries = 2000

type nasEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size,omitempty"`
}

var nasImageExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true,
	".bmp": true, ".gif": true, ".ico": true,
}

// handleNASFiles lists folders and image files under the mounted storage
// volumes for the icon picker. The browser never walks outside those roots.
func (s *Service) handleNASFiles(w http.ResponseWriter, r *http.Request) {
	roots := s.fileRoots(r)
	raw := strings.TrimSpace(r.URL.Query().Get("path"))
	if raw == "" {
		entries := make([]nasEntry, 0, len(roots))
		for _, root := range roots {
			entries = append(entries, nasEntry{Name: fileRootLabel(root), Path: root, Dir: true})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"path": "", "parent": "", "roots": true, "entries": entries,
		})
		return
	}

	clean := filepath.Clean(raw)
	root, ok := matchFileRoot(clean, roots)
	if !ok {
		writeError(w, http.StatusBadRequest, "outside_roots", "只能浏览存储空间里的文件")
		return
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", "无法打开存储空间："+shortError(err))
		return
	}
	realPath, err := filepath.EvalSymlinks(clean)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", "无法打开目录："+shortError(err))
		return
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		writeError(w, http.StatusBadRequest, "outside_roots", "只能浏览存储空间里的文件")
		return
	}
	info, err := os.Stat(realPath)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "not_a_directory", "这个路径不是文件夹")
		return
	}
	dirEntries, err := os.ReadDir(realPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, "unreadable", "无法读取这个文件夹："+shortError(err))
		return
	}

	entries := make([]nasEntry, 0, len(dirEntries))
	for _, e := range dirEntries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		child := filepath.Join(clean, name)
		if e.IsDir() {
			entries = append(entries, nasEntry{Name: name, Path: child, Dir: true})
			continue
		}
		if !nasImageExt[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		var size int64
		if fi, err := e.Info(); err == nil {
			size = fi.Size()
		}
		entries = append(entries, nasEntry{Name: name, Path: child, Size: size})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	if len(entries) > maxNASEntries {
		entries = entries[:maxNASEntries]
	}

	parent := ""
	if filepath.Clean(clean) != filepath.Clean(root) {
		parent = filepath.Dir(clean)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": clean, "parent": parent, "roots": false, "entries": entries,
	})
}

// fileRoots is the allow-list for the browser: the configured roots in tests,
// otherwise the mounted /volN volumes.
func (s *Service) fileRoots(r *http.Request) []string {
	if len(s.cfg.FileRoots) > 0 {
		roots := make([]string, 0, len(s.cfg.FileRoots))
		for _, p := range s.cfg.FileRoots {
			if filepath.IsAbs(p) {
				roots = append(roots, filepath.Clean(p))
			}
		}
		return roots
	}
	_, vols := s.VolumeInfo(r.Context())
	roots := make([]string, 0, len(vols))
	for _, v := range vols {
		if v != "" {
			roots = append(roots, "/vol"+v)
		}
	}
	return roots
}

func matchFileRoot(path string, roots []string) (string, bool) {
	clean := filepath.Clean(path)
	for _, root := range roots {
		root = filepath.Clean(root)
		if clean == root || strings.HasPrefix(clean, root+string(os.PathSeparator)) {
			return root, true
		}
	}
	return "", false
}

func fileRootLabel(root string) string {
	base := filepath.Base(root)
	if strings.HasPrefix(filepath.ToSlash(root), "/vol") {
		if n := strings.TrimPrefix(filepath.ToSlash(root), "/vol"); n != "" && !strings.Contains(n, "/") {
			if _, err := parseDigits(n); err == nil {
				return "存储空间 " + n
			}
		}
	}
	return base
}
