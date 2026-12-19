package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/types"
)

//go:embed ui.html
var uiHTML []byte

const playIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><defs><linearGradient id="p" x1="0" y1="0" x2="1" y2="1"><stop offset="0%" stop-color="#f59e0b"/><stop offset="100%" stop-color="#ef4444"/></linearGradient></defs><rect width="64" height="64" rx="16" fill="url(#p)"/><path d="M24 18l24 14-24 14z" fill="#fff"/></svg>`

const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0%" stop-color="#0284c7"/><stop offset="100%" stop-color="#0d9488"/></linearGradient></defs><rect width="64" height="64" rx="16" fill="url(#g)"/><path d="M18 22h10l6 10-6 10H18l6-10zm14 0h10l6 10-6 10H32l6-10z" fill="#fff"/></svg>`

var videoExts = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true,
	".webm": true, ".m4v": true, ".wmv": true, ".ts": true, ".flv": true,
}

var potCandidates = []string{
	`C:\Program Files\DAUM\PotPlayer\PotPlayerMini64.exe`,
	`C:\Program Files (x86)\DAUM\PotPlayer\PotPlayerMini.exe`,
}

type TorrentMeta struct {
	InfoHash   string
	AddedAt    time.Time
	AutoPlay   bool
	Played     bool
	Paused     bool
	LastRx     int64
	LastAt     time.Time
	DlBps      int64
	SeekRatio  float64 // 0..1 last HTTP stream offset requested
	SeekActive bool
	Pinned     map[int]bool
	Verified   map[int]bool
}

type StreamEvent struct {
	ID       int64   `json:"id"`
	Time     string  `json:"ts"`
	InfoHash string  `json:"infoHash"`
	File     string  `json:"file"`
	Method   string  `json:"method"`
	Range    string  `json:"range"`
	Offset   float64 `json:"offset"` // 0..100
	Bytes    int64   `json:"bytes"`
	Ms       int64   `json:"ms"`
	Active   bool    `json:"active"`
}

type countingResponseWriter struct {
	http.ResponseWriter
	bytes  atomic.Int64
	status int
}

func (w *countingResponseWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.bytes.Add(int64(n))
	}
	return n, err
}

type Server struct {
	cl        *torrent.Client
	lm        *LineManager
	dialer    *DualTCPDialer
	hub       *LogHub
	addr      string
	baseURL   string
	saveDir   string
	startedAt time.Time
	quitCh    chan struct{}
	quitOnce  sync.Once

	mu        sync.Mutex
	meta      map[string]*TorrentMeta
	streams   []StreamEvent
	streamSeq atomic.Int64

	thumbMu       sync.Mutex
	thumbCache    map[string][]byte
	thumbTried    map[string]time.Time
	probeMu       sync.Mutex
	probeCache    map[string]string
	probeInFlight map[string]bool
	sessions      *SessionStore
	peakBps       int64
}

func NewServer(cl *torrent.Client, lm *LineManager, dialer *DualTCPDialer, hub *LogHub, sessions *SessionStore, addr, saveDir string, quitCh chan struct{}) *Server {
	return &Server{
		cl:            cl,
		lm:            lm,
		dialer:        dialer,
		hub:           hub,
		sessions:      sessions,
		addr:          addr,
		baseURL:       "http://" + addr,
		saveDir:       saveDir,
		startedAt:     time.Now(),
		quitCh:        quitCh,
		meta:          make(map[string]*TorrentMeta),
		streams:       make([]StreamEvent, 0, 80),
		thumbCache:    make(map[string][]byte),
		thumbTried:    make(map[string]time.Time),
		probeCache:    make(map[string]string),
		probeInFlight: make(map[string]bool),
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleUI)
	mux.HandleFunc("/favicon.ico", s.handleFavicon)
	mux.HandleFunc("/assets/potplayer.png", s.handlePotIcon)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/add", s.handleAdd)
	mux.HandleFunc("/api/remove", s.handleRemove)
	mux.HandleFunc("/api/pause", s.handlePause)
	mux.HandleFunc("/api/reannounce", s.handleReannounce)
	mux.HandleFunc("/api/mode", s.handleMode)
	mux.HandleFunc("/api/play", s.handlePlay)
	mux.HandleFunc("/api/quit", s.handleQuit)
	mux.HandleFunc("/api/logs", s.handleLogs)
	mux.HandleFunc("/api/logs/stream", s.handleLogsSSE)
	mux.HandleFunc("/api/logs/clear", s.handleLogsClear)
	mux.HandleFunc("/api/logs/download", s.handleLogsDownload)
	mux.HandleFunc("/api/thumb/", s.handleThumb)
	mux.HandleFunc("/api/library", s.handleLibrary)
	mux.HandleFunc("/api/library/play", s.handleLibPlay)
	mux.HandleFunc("/api/library/reveal", s.handleLibReveal)
	mux.HandleFunc("/api/library/delete", s.handleLibDelete)
	mux.HandleFunc("/api/library/clear", s.handleLibClear)
	mux.HandleFunc("/api/lib/thumb", s.handleLibThumb)
	mux.HandleFunc("/api/open-folder", s.handleOpenFolder)
	mux.HandleFunc("/api/debug/pieces", s.handleDebugPieces)
	mux.HandleFunc("/playlist/", s.handlePlaylist)
	mux.HandleFunc("/stream/", s.handleStream)
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func isVideoFile(name string) bool {
	return videoExts[strings.ToLower(filepath.Ext(name))]
}

func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(uiHTML)
}

func (s *Server) handleFavicon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(faviconSVG))
}

func (s *Server) handlePotIcon(w http.ResponseWriter, _ *http.Request) {
	// Use locally extracted PotPlayer icon if present beside the binary, else clean SVG fallback.
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "assets", "potplayer.png")
		if data, rerr := os.ReadFile(p); rerr == nil && len(data) > 0 {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "public, max-age=86400")
			_, _ = w.Write(data)
			return
		}
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(playIconSVG))
}

func diskSpace(path string) (freeBytes, totalBytes uint64) {
	root := filepath.VolumeName(path) + `\`
	ptr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return 0, 0
	}
	k32 := syscall.NewLazyDLL("kernel32.dll")
	proc := k32.NewProc("GetDiskFreeSpaceExW")
	var freeAvail, total, totalFree uint64
	r1, _, _ := proc.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r1 == 0 {
		return 0, 0
	}
	return freeAvail, total
}

type FileSnapshot struct {
	Index          int    `json:"index"`
	Name           string `json:"name"`
	Path           string `json:"path"`
	Length         int64  `json:"length"`
	BytesCompleted int64  `json:"bytesCompleted"`
	IsVideo        bool   `json:"isVideo"`
	StreamURL      string `json:"streamUrl"`
	ThumbURL       string `json:"thumbUrl"`
}

type PeerSnapshot struct {
	Addr         string  `json:"addr"`
	Line         string  `json:"line"`
	Source       string  `json:"source"`
	Network      string  `json:"network"`
	DlBps        float64 `json:"dlBps"`
	BytesRead    int64   `json:"bytesRead"`
	BytesWritten int64   `json:"bytesWritten"`
	Pieces       int     `json:"pieces"`
}

type TorrentSnapshot struct {
	InfoHash         string         `json:"infoHash"`
	Name             string         `json:"name"`
	GotInfo          bool           `json:"gotInfo"`
	Paused           bool           `json:"paused"`
	Length           int64          `json:"length"`
	BytesCompleted   int64          `json:"bytesCompleted"`
	BytesWasted      int64          `json:"bytesWasted"`
	DlBps            int64          `json:"dlBps"`
	EtaSec           int64          `json:"etaSec"`
	TotalPeers       int            `json:"totalPeers"`
	ActivePeers      int            `json:"activePeers"`
	ConnectedSeeders int            `json:"connectedSeeders"`
	HalfOpenPeers    int            `json:"halfOpenPeers"`
	PieceCount       int            `json:"pieceCount"`
	PieceLength      int64          `json:"pieceLength"`
	PieceMap         string         `json:"pieceMap"`
	SeekRatio        float64        `json:"seekRatio"`
	PrimaryVideoIdx  int            `json:"primaryVideoIdx"`
	Files            []FileSnapshot `json:"files"`
	Peers            []PeerSnapshot `json:"peers"`
}

func buildPieceMap(t *torrent.Torrent, pinned map[int]bool, maxCols int) string {
	n := t.NumPieces()
	if n <= 0 {
		return ""
	}
	if maxCols <= 0 {
		maxCols = 280
	}
	cols := n
	if cols > maxCols {
		cols = maxCols
	}
	// 0=missing, 1=partial, 2=complete, 3=pinned(missing/partial)
	runs := t.PieceStateRuns()
	states := make([]byte, 0, n)
	idx := 0
	for _, r := range runs {
		for i := 0; i < r.Length; i++ {
			var code byte = 0
			if r.Complete {
				code = 2
			} else if r.Partial {
				code = 1
			} else if pinned != nil && pinned[idx] {
				code = 3
			}
			states = append(states, code)
			idx++
		}
	}
	if len(states) == 0 {
		return ""
	}
	out := make([]byte, cols)
	for c := 0; c < cols; c++ {
		start := (c * len(states)) / cols
		end := ((c + 1) * len(states)) / cols
		if end <= start {
			end = start + 1
		}
		if end > len(states) {
			end = len(states)
		}
		allComplete := true
		hasPartial := false
		hasPinned := false
		for i := start; i < end; i++ {
			if states[i] != 2 {
				allComplete = false
			}
			if states[i] == 1 {
				hasPartial = true
			}
			if states[i] == 3 {
				hasPinned = true
			}
		}
		switch {
		case allComplete:
			out[c] = '2'
		case hasPartial:
			out[c] = '1'
		case hasPinned:
			out[c] = '3'
		default:
			out[c] = '0'
		}
	}
	return string(out)
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	lines, routeOk, routeNote, dualActive, mode := s.lm.Snapshot()
	torrents := s.cl.Torrents()
	now := time.Now()
	diskFree, diskTotal := diskSpace(s.saveDir)

	out := make([]TorrentSnapshot, 0, len(torrents))
	for _, t := range torrents {
		ih := t.InfoHash().HexString()
		st := t.Stats()
		readBytes := st.BytesReadData.Int64()

		s.mu.Lock()
		m, ok := s.meta[ih]
		if !ok {
			m = &TorrentMeta{InfoHash: ih, AddedAt: now, LastRx: readBytes, LastAt: now, Pinned: map[int]bool{}}
			s.meta[ih] = m
		}
		dt := now.Sub(m.LastAt).Seconds()
		if dt >= 0.5 {
			delta := readBytes - m.LastRx
			if delta < 0 {
				delta = 0
			}
			m.DlBps = int64(float64(delta) / dt)
			m.LastRx = readBytes
			m.LastAt = now
		}
		dlBps := m.DlBps
		paused := m.Paused
		seekRatio := m.SeekRatio
		pinnedCopy := make(map[int]bool, len(m.Pinned))
		for k, v := range m.Pinned {
			pinnedCopy[k] = v
		}
		s.mu.Unlock()

		ts := TorrentSnapshot{
			InfoHash:         ih,
			Name:             t.Name(),
			GotInfo:          t.Info() != nil,
			Paused:           paused,
			DlBps:            dlBps,
			BytesWasted:      st.BytesReadData.Int64() - st.BytesReadUsefulData.Int64(),
			TotalPeers:       st.TotalPeers,
			ActivePeers:      st.ActivePeers,
			ConnectedSeeders: st.ConnectedSeeders,
			HalfOpenPeers:    st.HalfOpenPeers,
			SeekRatio:        seekRatio,
			PrimaryVideoIdx:  -1,
		}
		if ts.BytesWasted < 0 {
			ts.BytesWasted = 0
		}
		if t.Info() != nil {
			ts.Length = t.Length()
			ts.BytesCompleted = t.BytesCompleted()
			if dlBps > 0 && ts.Length > ts.BytesCompleted {
				ts.EtaSec = (ts.Length - ts.BytesCompleted) / dlBps
			}
			ts.PieceCount = t.NumPieces()
			ts.PieceLength = t.Info().PieceLength
			ts.PieceMap = buildPieceMap(t, pinnedCopy, 280)
			files := t.Files()
			ts.Files = make([]FileSnapshot, 0, len(files))
			var bestLen int64 = -1
			for idx, f := range files {
				disp := f.DisplayPath()
				base := filepath.Base(disp)
				isVid := isVideoFile(base)
				if isVid && f.Length() > bestLen {
					bestLen = f.Length()
					ts.PrimaryVideoIdx = idx
				}
				thumb := ""
				if isVid && f.BytesCompleted() >= 2<<20 {
					thumb = fmt.Sprintf("/api/thumb/%s/%d", ih, idx)
				}
				ts.Files = append(ts.Files, FileSnapshot{
					Index:          idx,
					Name:           base,
					Path:           disp,
					Length:         f.Length(),
					BytesCompleted: f.BytesCompleted(),
					IsVideo:        isVid,
					StreamURL:      fmt.Sprintf("%s/stream/%s/%d/%s", s.baseURL, ih, idx, url.PathEscape(base)),
					ThumbURL:       thumb,
				})
			}
		}

		// Live peer table
		pcs := t.PeerConns()
		peers := make([]PeerSnapshot, 0, len(pcs))
		for _, pc := range pcs {
			if pc == nil {
				continue
			}
			addr := pc.RemoteAddr.String()
			ps := pc.Stats()
			peers = append(peers, PeerSnapshot{
				Addr:         addr,
				Line:         s.dialer.LineForPeer(addr),
				Source:       string(pc.Discovery),
				Network:      pc.Network,
				DlBps:        ps.DownloadRate,
				BytesRead:    ps.BytesReadData.Int64(),
				BytesWritten: ps.BytesWrittenData.Int64(),
				Pieces:       ps.RemotePieceCount,
			})
		}
		sort.Slice(peers, func(i, j int) bool {
			return peers[i].BytesRead > peers[j].BytesRead
		})
		if len(peers) > 120 {
			peers = peers[:120]
		}
		ts.Peers = peers
		out = append(out, ts)
	}

	s.mu.Lock()
	streamsCopy := make([]StreamEvent, len(s.streams))
	copy(streamsCopy, s.streams)
	s.mu.Unlock()

	dhtNodes := 0
	for _, ds := range s.cl.DhtServers() {
		if ds != nil {
			b, _ := json.Marshal(ds.Stats())
			var m map[string]any
			if json.Unmarshal(b, &m) == nil {
				if v, ok := m["TotalNodes"].(float64); ok {
					dhtNodes += int(v)
				} else if v, ok := m["GoodNodes"].(float64); ok {
					dhtNodes += int(v)
				}
			}
		}
	}

	libItems, libBytes := s.scanLibrary()
	var curCombined int64
	if l, ok := lines["Wi-Fi"]; ok {
		curCombined += l.RxBps
	}
	if l, ok := lines["Broadband Connection"]; ok {
		curCombined += l.RxBps
	}
	// Also include total torrent read rate so built-in uTP peer traffic is accurately shown
	var totalTorrentBps int64
	for _, ts := range out {
		totalTorrentBps += ts.DlBps
	}
	if totalTorrentBps > curCombined {
		curCombined = totalTorrentBps
	}
	s.mu.Lock()
	if curCombined > s.peakBps {
		s.peakBps = curCombined
	}
	peakBps := s.peakBps
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"saveDir":         s.saveDir,
		"routeOk":         routeOk,
		"routeNote":       routeNote,
		"dualActive":      dualActive,
		"mode":            mode,
		"uptimeSec":       int64(time.Since(s.startedAt).Seconds()),
		"listenPort":      s.cl.LocalPort(),
		"dhtServers":      len(s.cl.DhtServers()),
		"dhtNodes":        dhtNodes,
		"diskFree":        diskFree,
		"diskTotal":       diskTotal,
		"goVersion":       runtime.Version(),
		"logCounts":       s.hub.Counts(),
		"lines":           lines,
		"history":         s.lm.History(),
		"streams":         streamsCopy,
		"torrents":        out,
		"library":         libItems,
		"librarySize":     libBytes,
		"peakBps":         peakBps,
		"totalTorrentBps": totalTorrentBps,
	})
}

var boostTrackers = [][]string{
	{"udp://tracker.opentrackr.org:1337/announce"},
	{"udp://open.stealth.si:80/announce"},
	{"udp://tracker.torrent.eu.org:451/announce"},
	{"udp://exodus.desync.com:6969/announce"},
	{"udp://open.demonii.com:1337/announce"},
	{"udp://explodie.org:6969/announce"},
	{"udp://tracker.moeking.me:6969/announce"},
	{"http://tracker.opentrackr.org:1337/announce"},
}

func (s *Server) registerTorrent(t *torrent.Torrent, autoPlay bool) {
	ih := t.InfoHash().HexString()
	t.SetMaxEstablishedConns(250)
	t.AddTrackers(boostTrackers)
	s.mu.Lock()
	s.meta[ih] = &TorrentMeta{
		InfoHash: ih,
		AddedAt:  time.Now(),
		AutoPlay: autoPlay,
		LastAt:   time.Now(),
		Pinned:   map[int]bool{},
	}
	s.mu.Unlock()
	s.hub.Logf("INFO", "TORRENT", "Registered %s (%s) autoPlay=%v", t.Name(), ih[:12], autoPlay)

	go func() {
		<-t.GotInfo()
		s.hub.Logf("INFO", "TORRENT", "Metadata ready: %s (%d files, %d pieces, %.2f MB)",
			t.Name(), len(t.Files()), t.NumPieces(), float64(t.Length())/1048576)

		bestIdx := -1
		var bestLen int64 = -1
		for idx, f := range t.Files() {
			if isVideoFile(f.DisplayPath()) {
				if f.Length() > bestLen {
					bestLen = f.Length()
					bestIdx = idx
				}
			}
		}
		if bestIdx < 0 {
			t.DownloadAll()
		} else {
			// Pin head & tail with PiecePriorityNow BEFORE bulk f.Download() so the very first
			// peer requests grab MKV header + Cues / MP4 moov atom immediately.
			s.pinHeaderAndTail(t.Files()[bestIdx], false)
			for _, f := range t.Files() {
				if isVideoFile(f.DisplayPath()) {
					f.Download()
				}
			}
		}

		if autoPlay && bestIdx >= 0 {
			s.mu.Lock()
			m := s.meta[ih]
			shouldPlay := m != nil && !m.Played
			if shouldPlay {
				m.Played = true
			}
			s.mu.Unlock()
			if shouldPlay {
				if err := s.launchPotPlayer(t, bestIdx, false); err != nil {
					s.hub.Logf("ERROR", "POTPLAYER", "auto-play error: %v", err)
				}
			}
		}
	}()
}

func (s *Server) pinHeaderAndTail(f *torrent.File, quiet bool) {
	t := f.Torrent()
	info := t.Info()
	if info == nil || info.PieceLength <= 0 {
		return
	}
	ih := t.InfoHash().HexString()
	const pinBytes int64 = 4 << 20
	headEnd := f.Offset() + pinBytes
	if headEnd > f.Offset()+f.Length() {
		headEnd = f.Offset() + f.Length()
	}
	tailStart := f.Offset() + f.Length() - pinBytes
	if tailStart < f.Offset() {
		tailStart = f.Offset()
	}

	firstPiece := int(f.Offset() / info.PieceLength)
	headEndPiece := int((headEnd - 1) / info.PieceLength)
	tailStartPiece := int(tailStart / info.PieceLength)
	lastPiece := int((f.Offset() + f.Length() - 1) / info.PieceLength)

	pinned := 0
	var needVerify []int
	s.mu.Lock()
	m := s.meta[ih]
	if m != nil && m.Pinned == nil {
		m.Pinned = map[int]bool{}
	}
	if m != nil && m.Verified == nil {
		m.Verified = map[int]bool{}
	}
	// Use PiecePriorityNow so head (header) and tail (MKV Cues / MP4 moov) ALWAYS beat
	// background download and read-ahead — prevents PotPlayer's 5s HTTP timeout loop.
	for i := firstPiece; i <= headEndPiece && i < t.NumPieces(); i++ {
		if !t.PieceState(i).Complete {
			t.Piece(i).SetPriority(types.PiecePriorityNow)
			if m != nil && !m.Verified[i] {
				m.Verified[i] = true
				needVerify = append(needVerify, i)
			}
		}
		if m != nil {
			m.Pinned[i] = true
		}
		pinned++
	}
	for i := tailStartPiece; i <= lastPiece && i < t.NumPieces(); i++ {
		if !t.PieceState(i).Complete {
			t.Piece(i).SetPriority(types.PiecePriorityNow)
			if m != nil && !m.Verified[i] {
				m.Verified[i] = true
				needVerify = append(needVerify, i)
			}
		}
		if m != nil {
			m.Pinned[i] = true
		}
		pinned++
	}
	s.mu.Unlock()
	if len(needVerify) > 0 {
		go func(ids []int) {
			for _, id := range ids {
				t.Piece(id).VerifyData()
			}
		}(needVerify)
	}
	if !quiet {
		s.hub.Logf("INFO", "PIECE", "Pinned %d head/tail pieces (NOW) for %s (head %d-%d, tail %d-%d)",
			pinned, filepath.Base(f.DisplayPath()), firstPiece, headEndPiece, tailStartPiece, lastPiece)
	}
}

func (s *Server) handleDebugPieces(w http.ResponseWriter, r *http.Request) {
	ih := r.URL.Query().Get("ih")
	t := s.findTorrent(ih)
	if t == nil || t.Info() == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	from, _ := strconv.Atoi(r.URL.Query().Get("from"))
	to, _ := strconv.Atoi(r.URL.Query().Get("to"))
	if to <= from || to > t.NumPieces() {
		to = t.NumPieces()
	}
	if to-from > 64 {
		from = to - 64
	}
	rows := make([]map[string]any, 0, to-from)
	for i := from; i < to; i++ {
		ps := t.PieceState(i)
		rows = append(rows, map[string]any{
			"i":        i,
			"complete": ps.Complete,
			"partial":  ps.Partial,
			"checking": ps.Checking,
			"queued":   ps.QueuedForHash,
			"prio":     int(ps.Priority),
			"ok":       ps.Ok,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"pieces": rows, "numPieces": t.NumPieces()})
}

func (s *Server) boostRangePieces(f *torrent.File, offsetBytes int64, count int) {
	t := f.Torrent()
	info := t.Info()
	if info == nil || info.PieceLength <= 0 {
		return
	}
	p := int((f.Offset() + offsetBytes) / info.PieceLength)
	if p < 0 {
		p = 0
	}
	for i := p; i < p+count && i < t.NumPieces(); i++ {
		if !t.PieceState(i).Complete {
			t.Piece(i).SetPriority(types.PiecePriorityNow)
		}
	}
}

func (s *Server) handleAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	ct := r.Header.Get("Content-Type")
	var (
		t        *torrent.Torrent
		err      error
		autoPlay bool
	)

	var magnetUsed string
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err = r.ParseMultipartForm(32 << 20); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		autoPlay = r.FormValue("autoPlay") == "1" || r.FormValue("autoPlay") == "true"
		file, hdr, ferr := r.FormFile("torrent")
		if ferr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing torrent file"})
			return
		}
		defer file.Close()
		tmp, terr := os.CreateTemp("", "dualtorrent-*.torrent")
		if terr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": terr.Error()})
			return
		}
		tmpName := tmp.Name()
		defer os.Remove(tmpName)
		if _, err = io.Copy(tmp, file); err != nil {
			tmp.Close()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		tmp.Close()
		t, err = s.cl.AddTorrentFromFile(tmpName)
		s.hub.Logf("INFO", "TORRENT", "Added .torrent file: %s", hdr.Filename)
	} else {
		var body struct {
			Magnet   string `json:"magnet"`
			File     string `json:"file"`
			AutoPlay bool   `json:"autoPlay"`
		}
		if err = json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		autoPlay = body.AutoPlay
		if strings.TrimSpace(body.Magnet) != "" {
			magnetUsed = strings.TrimSpace(body.Magnet)
			t, err = s.cl.AddMagnet(magnetUsed)
		} else if strings.TrimSpace(body.File) != "" {
			t, err = s.cl.AddTorrentFromFile(strings.TrimSpace(body.File))
		} else {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provide magnet or torrent file"})
			return
		}
	}
	if err != nil {
		s.hub.Logf("ERROR", "TORRENT", "Add failed: %v", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.registerTorrent(t, autoPlay)
	if s.sessions != nil && magnetUsed != "" {
		s.sessions.Put(SavedSession{
			InfoHash: t.InfoHash().HexString(),
			Magnet:   magnetUsed,
			Name:     t.Name(),
			AddedAt:  time.Now().Unix(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"infoHash": t.InfoHash().HexString(),
		"name":     t.Name(),
	})
}

func (s *Server) findTorrent(ihHex string) *torrent.Torrent {
	ihHex = strings.ToLower(strings.TrimSpace(ihHex))
	for _, t := range s.cl.Torrents() {
		if strings.ToLower(t.InfoHash().HexString()) == ihHex {
			return t
		}
	}
	return nil
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InfoHash string `json:"infoHash"`
		Paused   bool   `json:"paused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	t := s.findTorrent(body.InfoHash)
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "torrent not found"})
		return
	}
	if body.Paused {
		t.DisallowDataDownload()
		s.hub.Logf("INFO", "TORRENT", "Paused %s", t.Name())
	} else {
		t.AllowDataDownload()
		s.hub.Logf("INFO", "TORRENT", "Resumed %s", t.Name())
	}
	s.mu.Lock()
	if m := s.meta[strings.ToLower(body.InfoHash)]; m != nil {
		m.Paused = body.Paused
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "paused": body.Paused})
}

func (s *Server) handleReannounce(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InfoHash string `json:"infoHash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	t := s.findTorrent(body.InfoHash)
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "torrent not found"})
		return
	}
	// Kick tracker + DHT discovery fresh with extra public trackers
	go func() {
		t.AddTrackers(boostTrackers)
		t.AllowDataDownload()
		s.hub.Logf("INFO", "TORRENT", "Boosted trackers & refreshed peers for %s (total=%d active=%d)",
			t.Name(), t.Stats().TotalPeers, t.Stats().ActivePeers)
	}()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	mode := s.lm.SetMode(body.Mode)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": mode})
}

func (s *Server) handleRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	var body struct {
		InfoHash    string `json:"infoHash"`
		DeleteFiles bool   `json:"deleteFiles"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	t := s.findTorrent(body.InfoHash)
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "torrent not found"})
		return
	}
	name := t.Name()
	var pathsToDelete []string
	if body.DeleteFiles && t.Info() != nil {
		seenTop := map[string]bool{}
		for _, f := range t.Files() {
			p := filepath.Join(s.saveDir, filepath.FromSlash(f.Path()))
			pathsToDelete = append(pathsToDelete, p)
			parts := strings.SplitN(filepath.ToSlash(f.Path()), "/", 2)
			if len(parts) == 2 && parts[0] != "" {
				seenTop[filepath.Join(s.saveDir, parts[0])] = true
			}
		}
		for dir := range seenTop {
			pathsToDelete = append(pathsToDelete, dir)
		}
	}
	t.Drop()
	s.mu.Lock()
	delete(s.meta, strings.ToLower(body.InfoHash))
	s.mu.Unlock()
	if s.sessions != nil {
		s.sessions.Delete(body.InfoHash)
	}
	s.hub.Logf("INFO", "TORRENT", "Removed %s (deleteFiles=%v)", name, body.DeleteFiles)
	if body.DeleteFiles {
		go func() {
			time.Sleep(400 * time.Millisecond)
			for _, p := range pathsToDelete {
				_ = os.RemoveAll(p)
			}
		}()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func findPotPlayer() (string, error) {
	for _, p := range potCandidates {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("PotPlayerMini64.exe not found")
}

func (s *Server) launchPotPlayer(t *torrent.Torrent, fileIndex int, playlist bool) error {
	potExe, err := findPotPlayer()
	if err != nil {
		return err
	}
	var target string
	if playlist {
		target = fmt.Sprintf("%s/playlist/%s.dpl", s.baseURL, t.InfoHash().HexString())
	} else {
		files := t.Files()
		if fileIndex < 0 || fileIndex >= len(files) {
			return fmt.Errorf("file index out of range")
		}
		f := files[fileIndex]
		s.pinHeaderAndTail(f, false)
		base := filepath.Base(f.DisplayPath())
		target = fmt.Sprintf("%s/stream/%s/%d/%s", s.baseURL, t.InfoHash().HexString(), fileIndex, url.PathEscape(base))
	}
	cmd := exec.Command(potExe, target)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	s.hub.Logf("INFO", "POTPLAYER", "Launched PotPlayer -> %s", target)
	return nil
}

func (s *Server) handlePlay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	var body struct {
		InfoHash  string `json:"infoHash"`
		FileIndex int    `json:"fileIndex"`
		Playlist  bool   `json:"playlist"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	t := s.findTorrent(body.InfoHash)
	if t == nil || t.Info() == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "torrent not ready"})
		return
	}
	if err := s.launchPotPlayer(t, body.FileIndex, body.Playlist); err != nil {
		s.hub.Logf("ERROR", "POTPLAYER", "Launch failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePlaylist(w http.ResponseWriter, r *http.Request) {
	ih := strings.TrimPrefix(r.URL.Path, "/playlist/")
	ih = strings.TrimSuffix(ih, ".dpl")
	t := s.findTorrent(ih)
	if t == nil || t.Info() == nil {
		http.NotFound(w, r)
		return
	}
	var b strings.Builder
	b.WriteString("DAUMPLAYLIST\r\n")
	n := 0
	for idx, f := range t.Files() {
		base := filepath.Base(f.DisplayPath())
		if !isVideoFile(base) {
			continue
		}
		n++
		streamURL := fmt.Sprintf("%s/stream/%s/%d/%s", s.baseURL, t.InfoHash().HexString(), idx, url.PathEscape(base))
		fmt.Fprintf(&b, "%d*file*%s\r\n", n, streamURL)
		fmt.Fprintf(&b, "%d*title*%s\r\n", n, base)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.dpl"`, ih[:12]))
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	// /api/thumb/<ih>/<idx>
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/thumb/"), "/")
	if len(parts) < 2 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	key := strings.ToLower(parts[0]) + ":" + parts[1]
	s.thumbMu.Lock()
	if cached, ok := s.thumbCache[key]; ok {
		s.thumbMu.Unlock()
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(cached)
		return
	}
	if tried, ok := s.thumbTried[key]; ok && time.Since(tried) < 20*time.Second {
		s.thumbMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.thumbTried[key] = time.Now()
	s.thumbMu.Unlock()

	t := s.findTorrent(parts[0])
	idx, err := strconv.Atoi(parts[1])
	if t == nil || t.Info() == nil || err != nil || idx < 0 || idx >= len(t.Files()) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	f := t.Files()[idx]
	localPath := filepath.Join(s.saveDir, filepath.FromSlash(f.Path()))
	if st, serr := os.Stat(localPath); serr != nil || st.Size() < 1<<20 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error",
		"-ss", "3", "-i", localPath, "-frames:v", "1", "-vf", "scale=480:-2", "-f", "image2pipe", "-vcodec", "mjpeg", "-")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.Len() < 512 {
		// Try reading straight from 0s if 3s wasn't downloaded yet
		ctx2, cancel2 := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel2()
		cmd2 := exec.CommandContext(ctx2, "ffmpeg", "-hide_banner", "-loglevel", "error",
			"-i", localPath, "-frames:v", "1", "-vf", "scale=480:-2", "-f", "image2pipe", "-vcodec", "mjpeg", "-")
		cmd2.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		out.Reset()
		cmd2.Stdout = &out
		if err2 := cmd2.Run(); err2 != nil || out.Len() < 512 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	data := out.Bytes()
	s.thumbMu.Lock()
	s.thumbCache[key] = data
	s.thumbMu.Unlock()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(data)
}

func parseRangeOffset(hdr string, total int64) float64 {
	if hdr == "" || total <= 0 {
		return 0
	}
	if !strings.HasPrefix(hdr, "bytes=") {
		return 0
	}
	seg := strings.TrimPrefix(hdr, "bytes=")
	dash := strings.IndexByte(seg, '-')
	if dash <= 0 {
		return 0
	}
	start, err := strconv.ParseInt(seg[:dash], 10, 64)
	if err != nil || start < 0 {
		return 0
	}
	return float64(start) / float64(total)
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/stream/"), "/", 3)
	if len(parts) < 2 {
		http.Error(w, "bad stream path", http.StatusBadRequest)
		return
	}
	ih := strings.ToLower(parts[0])
	idx, err := strconv.Atoi(parts[1])
	if err != nil || idx < 0 {
		http.Error(w, "bad file index", http.StatusBadRequest)
		return
	}
	t := s.findTorrent(ih)
	if t == nil {
		http.NotFound(w, r)
		return
	}
	select {
	case <-t.GotInfo():
	case <-r.Context().Done():
		return
	case <-time.After(60 * time.Second):
		http.Error(w, "timeout waiting for metadata", http.StatusGatewayTimeout)
		return
	}
	files := t.Files()
	if idx >= len(files) {
		http.NotFound(w, r)
		return
	}
	f := files[idx]
	f.Download()
	s.pinHeaderAndTail(f, true)

	rng := r.Header.Get("Range")
	offset := parseRangeOffset(rng, f.Length())
	if offset > 0 && f.Length() > 0 {
		s.boostRangePieces(f, int64(offset*float64(f.Length())), 6)
	}
	base := filepath.Base(f.DisplayPath())
	t0 := time.Now()
	ev := StreamEvent{
		ID:       s.streamSeq.Add(1),
		Time:     t0.Format("15:04:05.000"),
		InfoHash: ih,
		File:     base,
		Method:   r.Method,
		Range:    rng,
		Offset:   offset * 100,
		Active:   true,
	}
	if ev.Range == "" {
		ev.Range = "bytes=0- (full)"
	}

	s.mu.Lock()
	if m := s.meta[ih]; m != nil {
		m.SeekRatio = offset
		m.SeekActive = true
	}
	s.streams = append([]StreamEvent{ev}, s.streams...)
	if len(s.streams) > 60 {
		s.streams = s.streams[:60]
	}
	s.mu.Unlock()

	s.hub.Logf("INFO", "STREAM", "%s %s range=%s (%.1f%%)", r.Method, base, ev.Range, ev.Offset)

	reader := f.NewReader()
	defer reader.Close()
	reader.SetContext(r.Context())
	// For tail index probes (MKV Cues / MP4 moov), keep read-ahead tight so we don't starve the exact byte.
	if offset >= 0.95 {
		reader.SetReadahead(4 << 20)
	} else {
		reader.SetReadahead(64 << 20)
	}
	reader.SetResponsive()

	ext := strings.ToLower(filepath.Ext(base))
	ctype := mime.TypeByExtension(ext)
	if ext == ".mkv" {
		ctype = "video/x-matroska"
	} else if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, strings.ReplaceAll(base, `"`, "")))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Accept-Ranges", "bytes")

	cw := &countingResponseWriter{ResponseWriter: w, status: 200}
	http.ServeContent(cw, r, base, time.Time{}, reader)

	ms := time.Since(t0).Milliseconds()
	sent := cw.bytes.Load()
	s.mu.Lock()
	for i := range s.streams {
		if s.streams[i].ID == ev.ID {
			s.streams[i].Bytes = sent
			s.streams[i].Ms = ms
			s.streams[i].Active = false
			break
		}
	}
	if m := s.meta[ih]; m != nil {
		m.SeekActive = false
	}
	s.mu.Unlock()
	s.hub.Logf("DEBUG", "STREAM", "done %s %s -> %d (%d B in %dms)", r.Method, base, cw.status, sent, ms)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	limit := 500
	if q := r.URL.Query().Get("limit"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			limit = v
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries": s.hub.Snapshot(limit),
		"counts":  s.hub.Counts(),
	})
}

func (s *Server) handleLogsSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := s.hub.Subscribe()
	defer unsub()

	// Replay recent entries first
	for _, e := range s.hub.Snapshot(300) {
		fmt.Fprintf(w, "data: %s\n\n", marshalCompact(e))
	}
	flusher.Flush()

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", marshalCompact(e))
			flusher.Flush()
		case <-ping.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleLogsClear(w http.ResponseWriter, r *http.Request) {
	s.hub.Clear()
	s.hub.Logf("INFO", "SYS", "Console log buffer cleared")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogsDownload(w http.ResponseWriter, _ *http.Request) {
	txt := s.hub.ExportText()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="dualtorrent.log"`)
	_, _ = w.Write([]byte(txt))
}

func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	s.hub.Logf("INFO", "SYS", "Quit requested from UI")
	go func() {
		time.Sleep(150 * time.Millisecond)
		s.quitOnce.Do(func() { close(s.quitCh) })
	}()
}
