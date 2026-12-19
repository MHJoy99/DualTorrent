package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type LibraryItem struct {
	Name      string `json:"name"`
	RelPath   string `json:"relPath"`
	FullPath  string `json:"fullPath"`
	Ext       string `json:"ext"`
	Size      int64  `json:"size"`
	ModTime   string `json:"modTime"`
	ModUnix   int64  `json:"modUnix"`
	IsVideo   bool   `json:"isVideo"`
	IsDir     bool   `json:"isDir"`
	Active    bool   `json:"active"`
	ThumbURL  string `json:"thumbUrl"`
	ProbeText string `json:"probeText"`
}

type SavedSession struct {
	InfoHash string `json:"infoHash"`
	Magnet   string `json:"magnet"`
	Name     string `json:"name"`
	AddedAt  int64  `json:"addedAt"`
}

type SessionStore struct {
	mu   sync.Mutex
	path string
	data map[string]SavedSession
}

func NewSessionStore(path string) *SessionStore {
	s := &SessionStore{
		path: path,
		data: make(map[string]SavedSession),
	}
	if raw, err := os.ReadFile(path); err == nil {
		var list []SavedSession
		if json.Unmarshal(raw, &list) == nil {
			for _, it := range list {
				if it.InfoHash != "" {
					s.data[strings.ToLower(it.InfoHash)] = it
				}
			}
		}
	}
	return s
}

func (s *SessionStore) Put(sess SavedSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess.InfoHash = strings.ToLower(sess.InfoHash)
	if sess.InfoHash == "" {
		return
	}
	s.data[sess.InfoHash] = sess
	s.saveLocked()
}

func (s *SessionStore) Delete(ih string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, strings.ToLower(ih))
	s.saveLocked()
}

func (s *SessionStore) List() []SavedSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SavedSession, 0, len(s.data))
	for _, v := range s.data {
		out = append(out, v)
	}
	return out
}

func (s *SessionStore) saveLocked() {
	list := make([]SavedSession, 0, len(s.data))
	for _, v := range s.data {
		list = append(list, v)
	}
	if b, err := json.MarshalIndent(list, "", "  "); err == nil {
		_ = os.WriteFile(s.path, b, 0o644)
	}
}

// safeJoinDir validates that relPath resolves strictly inside baseDir (no traversal).
func safeJoinDir(baseDir, relPath string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	cleanRel := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if cleanRel == "." || cleanRel == "" || filepath.IsAbs(cleanRel) {
		return "", fmt.Errorf("invalid relative path")
	}
	target := filepath.Join(absBase, cleanRel)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	baseWithSep := strings.ToLower(absBase)
	if !strings.HasSuffix(baseWithSep, string(os.PathSeparator)) {
		baseWithSep += string(os.PathSeparator)
	}
	if !strings.HasPrefix(strings.ToLower(absTarget), baseWithSep) {
		return "", fmt.Errorf("path escapes download directory")
	}
	return absTarget, nil
}

func isIgnoredFile(name string) bool {
	low := strings.ToLower(name)
	return low == ".torrent.bolt.db" ||
		strings.HasSuffix(low, ".bolt.db") ||
		strings.HasSuffix(low, ".part") ||
		low == "desktop.ini" ||
		low == "thumbs.db"
}

func (s *Server) scanLibrary() ([]LibraryItem, int64) {
	activePaths := map[string]bool{}
	for _, t := range s.cl.Torrents() {
		if t.Info() == nil {
			continue
		}
		for _, f := range t.Files() {
			p := filepath.Join(s.saveDir, filepath.FromSlash(f.Path()))
			activePaths[strings.ToLower(p)] = true
		}
	}

	items := make([]LibraryItem, 0, 16)
	var totalBytes int64
	_ = filepath.WalkDir(s.saveDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || path == s.saveDir || d.IsDir() {
			return nil
		}
		name := d.Name()
		if isIgnoredFile(name) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(s.saveDir, path)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		isVid := isVideoFile(name)
		size := info.Size()
		fullLow := strings.ToLower(path)
		isActive := activePaths[fullLow]
		// Don't clutter Downloaded Library with 0-byte placeholders or active in-progress torrent files
		if size == 0 || isActive {
			return nil
		}
		totalBytes += size
		thumb := ""
		probeText := ""
		if isVid && size >= 1<<20 {
			thumb = "/api/lib/thumb?path=" + urlQueryEscape(relSlash)
			probeText = s.cachedProbe(path)
		}
		items = append(items, LibraryItem{
			Name:      name,
			RelPath:   relSlash,
			FullPath:  path,
			Ext:       strings.ToUpper(strings.TrimPrefix(filepath.Ext(name), ".")),
			Size:      size,
			ModTime:   info.ModTime().Format("2006-01-02 15:04"),
			ModUnix:   info.ModTime().Unix(),
			IsVideo:   isVid,
			Active:    false,
			ThumbURL:  thumb,
			ProbeText: probeText,
		})
		return nil
	})
	sort.Slice(items, func(i, j int) bool {
		return items[i].ModUnix > items[j].ModUnix
	})
	return items, totalBytes
}

func urlQueryEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func (s *Server) cachedProbe(fullPath string) string {
	s.probeMu.Lock()
	if v, ok := s.probeCache[fullPath]; ok {
		s.probeMu.Unlock()
		return v
	}
	if s.probeInFlight[fullPath] {
		s.probeMu.Unlock()
		return ""
	}
	s.probeInFlight[fullPath] = true
	s.probeMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error",
			"-show_entries", "format=duration:stream=codec_type,codec_name,width,height",
			"-of", "json", fullPath)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		out, err := cmd.Output()
		summary := ""
		if err == nil {
			var res struct {
				Format struct {
					Duration string `json:"duration"`
				} `json:"format"`
				Streams []struct {
					Type   string `json:"codec_type"`
					Codec  string `json:"codec_name"`
					Width  int    `json:"width"`
					Height int    `json:"height"`
				} `json:"streams"`
			}
			if json.Unmarshal(out, &res) == nil {
				var parts []string
				var vCodec, aCodec string
				var h int
				for _, st := range res.Streams {
					if st.Type == "video" && vCodec == "" {
						vCodec = strings.ToUpper(st.Codec)
						h = st.Height
					} else if st.Type == "audio" && aCodec == "" {
						aCodec = strings.ToUpper(st.Codec)
					}
				}
				if h > 0 {
					parts = append(parts, fmt.Sprintf("%dp", h))
				}
				if vCodec != "" {
					parts = append(parts, vCodec)
				}
				if aCodec != "" {
					parts = append(parts, aCodec)
				}
				if res.Format.Duration != "" {
					var sec float64
					if _, err := fmt.Sscanf(res.Format.Duration, "%f", &sec); err == nil && sec > 0 {
						d := int(sec)
						if d >= 3600 {
							parts = append(parts, fmt.Sprintf("%dh %dm", d/3600, (d%3600)/60))
						} else {
							parts = append(parts, fmt.Sprintf("%dm %ds", d/60, d%60))
						}
					}
				}
				summary = strings.Join(parts, " · ")
			}
		}
		s.probeMu.Lock()
		s.probeCache[fullPath] = summary
		delete(s.probeInFlight, fullPath)
		s.probeMu.Unlock()
	}()
	return ""
}

func (s *Server) extractThumb(fullPath string, key string) ([]byte, bool) {
	s.thumbMu.Lock()
	if cached, ok := s.thumbCache[key]; ok {
		s.thumbMu.Unlock()
		return cached, true
	}
	if tried, ok := s.thumbTried[key]; ok && time.Since(tried) < 20*time.Second {
		s.thumbMu.Unlock()
		return nil, false
	}
	s.thumbTried[key] = time.Now()
	s.thumbMu.Unlock()

	st, err := os.Stat(fullPath)
	if err != nil || st.Size() < 1<<20 {
		return nil, false
	}
	for _, seek := range []string{"18", "3", "0"} {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		cmd := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error",
			"-ss", seek, "-i", fullPath, "-frames:v", "1", "-vf", "scale=520:-2", "-q:v", "4", "-f", "image2pipe", "-vcodec", "mjpeg", "-")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		var out bytes.Buffer
		cmd.Stdout = &out
		err := cmd.Run()
		cancel()
		if err == nil && out.Len() >= 512 {
			data := out.Bytes()
			s.thumbMu.Lock()
			s.thumbCache[key] = data
			s.thumbMu.Unlock()
			return data, true
		}
	}
	return nil, false
}

func (s *Server) handleLibThumb(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	full, err := safeJoinDir(s.saveDir, rel)
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	data, ok := s.extractThumb(full, "lib:"+strings.ToLower(full))
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(data)
}

func (s *Server) handleLibrary(w http.ResponseWriter, _ *http.Request) {
	items, total := s.scanLibrary()
	writeJSON(w, http.StatusOK, map[string]any{
		"items":      items,
		"totalBytes": total,
		"saveDir":    s.saveDir,
	})
}

func (s *Server) handleLibPlay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	full, err := safeJoinDir(s.saveDir, body.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	potExe, err := findPotPlayer()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	cmd := exec.Command(potExe, full)
	if err := cmd.Start(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	go func() { _ = cmd.Wait() }()
	s.hub.Logf("INFO", "POTPLAYER", "Opened local file in PotPlayer -> %s", filepath.Base(full))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLibReveal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	full, err := safeJoinDir(s.saveDir, body.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	cmd := exec.Command("explorer.exe", "/select,"+full)
	_ = cmd.Start()
	s.hub.Logf("INFO", "SYS", "Revealed in Explorer: %s", full)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleOpenFolder(w http.ResponseWriter, _ *http.Request) {
	cmd := exec.Command("explorer.exe", s.saveDir)
	_ = cmd.Start()
	s.hub.Logf("INFO", "SYS", "Opened folder in Explorer: %s", s.saveDir)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) dropTorrentMatchingPath(absTarget string) {
	lowTarget := strings.ToLower(absTarget)
	for _, t := range s.cl.Torrents() {
		if t.Info() == nil {
			continue
		}
		for _, f := range t.Files() {
			fp := strings.ToLower(filepath.Join(s.saveDir, filepath.FromSlash(f.Path())))
			if fp == lowTarget {
				ih := t.InfoHash().HexString()
				t.Drop()
				s.mu.Lock()
				delete(s.meta, strings.ToLower(ih))
				s.mu.Unlock()
				if s.sessions != nil {
					s.sessions.Delete(ih)
				}
				break
			}
		}
	}
}

func (s *Server) handleLibDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Paths []string `json:"paths"`
		Path  string   `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	targets := body.Paths
	if body.Path != "" {
		targets = append(targets, body.Path)
	}
	var deleted int
	var freed int64
	var errs []string
	for _, rel := range targets {
		full, err := safeJoinDir(s.saveDir, rel)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", rel, err))
			continue
		}
		var fsize int64
		st, serr := os.Stat(full)
		if serr == nil && st != nil {
			fsize = st.Size()
			freed += fsize
		}
		s.dropTorrentMatchingPath(full)
		// Small wait if torrent client just released mmap/file handle on Windows
		var rerr error
		for attempt := 0; attempt < 6; attempt++ {
			rerr = os.RemoveAll(full)
			if rerr == nil {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		if rerr != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", rel, rerr))
			continue
		}
		// Clean up empty parent dirs inside saveDir
		dir := filepath.Dir(full)
		for dir != s.saveDir && strings.HasPrefix(strings.ToLower(dir), strings.ToLower(s.saveDir)) {
			entries, _ := os.ReadDir(dir)
			if len(entries) > 0 {
				break
			}
			_ = os.Remove(dir)
			dir = filepath.Dir(dir)
		}
		s.thumbMu.Lock()
		delete(s.thumbCache, "lib:"+strings.ToLower(full))
		s.thumbMu.Unlock()
		s.probeMu.Lock()
		delete(s.probeCache, full)
		s.probeMu.Unlock()
		deleted++
		s.hub.Logf("INFO", "SYS", "Deleted from disk: %s (%d bytes)", rel, fsize)
	}
	if len(errs) > 0 && deleted == 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": strings.Join(errs, "; ")})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted, "freed": freed, "errors": errs})
}

func (s *Server) handleLibClear(w http.ResponseWriter, _ *http.Request) {
	items, _ := s.scanLibrary()
	var freed int64
	deleted := 0
	var errs []string
	for _, it := range items {
		s.dropTorrentMatchingPath(it.FullPath)
		var rerr error
		for attempt := 0; attempt < 6; attempt++ {
			rerr = os.RemoveAll(it.FullPath)
			if rerr == nil {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		if rerr != nil {
			errs = append(errs, it.Name+": "+rerr.Error())
			continue
		}
		freed += it.Size
		deleted++
	}
	s.thumbMu.Lock()
	s.thumbCache = map[string][]byte{}
	s.thumbMu.Unlock()
	s.probeMu.Lock()
	s.probeCache = map[string]string{}
	s.probeMu.Unlock()
	s.hub.Logf("WARN", "SYS", "Cleared library: deleted %d files, freed %d bytes", deleted, freed)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted, "freed": freed, "errors": errs})
}
