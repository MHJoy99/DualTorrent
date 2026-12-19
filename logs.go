package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type LogEntry struct {
	ID       int64  `json:"id"`
	Time     string `json:"ts"`
	Level    string `json:"level"` // DEBUG, INFO, WARN, ERROR
	Category string `json:"cat"`   // DIAL, ROUTE, STREAM, PIECE, TORRENT, POTPLAYER, ENGINE, SYS
	Message  string `json:"msg"`
}

type LogHub struct {
	mu       sync.RWMutex
	entries  []LogEntry
	max      int
	nextID   atomic.Int64
	subs     map[chan LogEntry]struct{}
	file     *os.File
	fileMu   sync.Mutex
	countsMu sync.Mutex
	counts   map[string]int64
}

func NewLogHub(max int, filePath string) *LogHub {
	if max <= 0 {
		max = 2500
	}
	h := &LogHub{
		entries: make([]LogEntry, 0, max),
		max:     max,
		subs:    make(map[chan LogEntry]struct{}),
		counts:  map[string]int64{"DEBUG": 0, "INFO": 0, "WARN": 0, "ERROR": 0},
	}
	if filePath != "" {
		if f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			h.file = f
		}
	}
	return h
}

func (h *LogHub) Close() {
	h.fileMu.Lock()
	defer h.fileMu.Unlock()
	if h.file != nil {
		_ = h.file.Close()
		h.file = nil
	}
}

func (h *LogHub) Logf(level, cat, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	h.Push(level, cat, msg)
}

func (h *LogHub) Push(level, cat, msg string) {
	level = strings.ToUpper(strings.TrimSpace(level))
	if level == "" {
		level = "INFO"
	}
	cat = strings.ToUpper(strings.TrimSpace(cat))
	if cat == "" {
		cat = "SYS"
	}
	now := time.Now()
	entry := LogEntry{
		ID:       h.nextID.Add(1),
		Time:     now.Format("15:04:05.000"),
		Level:    level,
		Category: cat,
		Message:  strings.TrimSpace(msg),
	}

	h.countsMu.Lock()
	h.counts[level]++
	h.countsMu.Unlock()

	h.mu.Lock()
	if len(h.entries) >= h.max {
		copy(h.entries, h.entries[1:])
		h.entries[len(h.entries)-1] = entry
	} else {
		h.entries = append(h.entries, entry)
	}
	subs := make([]chan LogEntry, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- entry:
		default:
			// Drop if a browser tab is completely stalled
		}
	}

	line := fmt.Sprintf("%s [%s] [%s] %s\n", now.Format("2006-01-02 15:04:05.000"), level, cat, entry.Message)
	fmt.Print(line)
	h.fileMu.Lock()
	if h.file != nil {
		_, _ = h.file.WriteString(line)
	}
	h.fileMu.Unlock()
}

func (h *LogHub) Snapshot(limit int) []LogEntry {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if limit <= 0 || limit > len(h.entries) {
		limit = len(h.entries)
	}
	start := len(h.entries) - limit
	out := make([]LogEntry, limit)
	copy(out, h.entries[start:])
	return out
}

func (h *LogHub) Clear() {
	h.mu.Lock()
	h.entries = h.entries[:0]
	h.mu.Unlock()
	h.countsMu.Lock()
	h.counts = map[string]int64{"DEBUG": 0, "INFO": 0, "WARN": 0, "ERROR": 0}
	h.countsMu.Unlock()
}

func (h *LogHub) Counts() map[string]int64 {
	h.countsMu.Lock()
	defer h.countsMu.Unlock()
	out := make(map[string]int64, len(h.counts))
	for k, v := range h.counts {
		out[k] = v
	}
	return out
}

func (h *LogHub) Subscribe() (chan LogEntry, func()) {
	ch := make(chan LogEntry, 128)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
		close(ch)
	}
}

// slogBridge forwards anacrolix/torrent's internal slog events straight into LogHub.
type slogBridge struct {
	hub   *LogHub
	attrs []slog.Attr
	group string
}

func NewSlogBridge(hub *LogHub) *slog.Logger {
	return slog.New(&slogBridge{hub: hub})
}

func (b *slogBridge) Enabled(_ context.Context, lvl slog.Level) bool {
	return lvl >= slog.LevelInfo
}

func (b *slogBridge) Handle(_ context.Context, r slog.Record) error {
	lvl := "INFO"
	switch {
	case r.Level >= slog.LevelError:
		lvl = "ERROR"
	case r.Level >= slog.LevelWarn:
		lvl = "WARN"
	case r.Level < slog.LevelInfo:
		lvl = "DEBUG"
	}
	var parts []string
	parts = append(parts, r.Message)
	for _, a := range b.attrs {
		parts = append(parts, fmt.Sprintf("%s=%v", a.Key, a.Value.Any()))
	}
	r.Attrs(func(a slog.Attr) bool {
		parts = append(parts, fmt.Sprintf("%s=%v", a.Key, a.Value.Any()))
		return true
	})
	b.hub.Push(lvl, "ENGINE", strings.Join(parts, " "))
	return nil
}

func (b *slogBridge) WithAttrs(attrs []slog.Attr) slog.Handler {
	merged := make([]slog.Attr, 0, len(b.attrs)+len(attrs))
	merged = append(merged, b.attrs...)
	merged = append(merged, attrs...)
	return &slogBridge{hub: b.hub, attrs: merged, group: b.group}
}

func (b *slogBridge) WithGroup(name string) slog.Handler {
	return &slogBridge{hub: b.hub, attrs: b.attrs, group: name}
}

// stdLogWriter captures Go standard log.Printf lines and pushes them to LogHub.
type stdLogWriter struct {
	hub *LogHub
}

func (w stdLogWriter) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if msg != "" {
		cat := "SYS"
		lvl := "INFO"
		low := strings.ToLower(msg)
		switch {
		case strings.Contains(low, "error") || strings.Contains(low, "fail"):
			lvl = "ERROR"
		case strings.Contains(low, "warn"):
			lvl = "WARN"
		}
		if strings.Contains(low, "stream ") {
			cat = "STREAM"
		} else if strings.Contains(low, "line ") || strings.Contains(low, "route") {
			cat = "ROUTE"
		} else if strings.Contains(low, "potplayer") {
			cat = "POTPLAYER"
		} else if strings.Contains(low, "metadata") || strings.Contains(low, "torrent") {
			cat = "TORRENT"
		}
		w.hub.Push(lvl, cat, msg)
	}
	return len(p), nil
}

func (h *LogHub) ExportText() string {
	entries := h.Snapshot(0)
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "%s [%s] [%s] %s\n", e.Time, e.Level, e.Category, e.Message)
	}
	return b.String()
}

func marshalCompact(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
