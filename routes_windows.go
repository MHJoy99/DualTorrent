package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var lineNames = []string{"Wi-Fi", "Broadband Connection"}

// LineInfo holds live state, byte counters, dial latency, and speed telemetry for one ISP interface.
type LineInfo struct {
	Alias       string
	IP          string
	IfIndex     int
	Gateway     string
	RxBytes     atomic.Int64
	TxBytes     atomic.Int64
	Dials       atomic.Int64
	DialOk      atomic.Int64
	DialErrors  atomic.Int64
	FallbackOk  atomic.Int64
	ActiveConns atomic.Int64
	LatencySum  atomic.Int64 // sum of dial ms
	LatencyCnt  atomic.Int64
	LastRxBytes int64
	LastTxBytes int64
	RxBps       atomic.Int64
	TxBps       atomic.Int64
}

type SpeedSample struct {
	Ts       string `json:"ts"`
	WifiBps  int64  `json:"wifi"`
	PppoeBps int64  `json:"pppoe"`
	TotalBps int64  `json:"total"`
}

type LineManager struct {
	mu        sync.RWMutex
	lines     map[string]*LineInfo
	order     []string
	rr        atomic.Uint64
	routeOk   bool
	routeNote string
	mode      string // "dual", "wifi", "pppoe"
	hub       *LogHub
	history   []SpeedSample
	histMu    sync.RWMutex
}

func NewLineManager(hub *LogHub) *LineManager {
	return &LineManager{
		lines:   make(map[string]*LineInfo),
		order:   make([]string, 0, 2),
		mode:    "dual",
		hub:     hub,
		history: make([]SpeedSample, 0, 90),
	}
}

func (m *LineManager) SetMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "wifi", "pppoe", "dual":
	default:
		mode = "dual"
	}
	m.mu.Lock()
	m.mode = mode
	m.mu.Unlock()
	if m.hub != nil {
		m.hub.Logf("INFO", "ROUTE", "Bonding mode switched to %s", strings.ToUpper(mode))
	}
	return mode
}

func (m *LineManager) GetMode() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mode
}

func runPS(script string) (string, error) {
	cmd := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (m *LineManager) Refresh() {
	script := `$o=@(); foreach($a in 'Wi-Fi','Broadband Connection'){ ` +
		`$i=Get-NetIPAddress -InterfaceAlias $a -AddressFamily IPv4 -ErrorAction SilentlyContinue | ` +
		`Where-Object { $_.IPAddress -notlike '169.254*' } | Select-Object -First 1; ` +
		`if($i){ $g=(Get-NetRoute -InterfaceAlias $a -DestinationPrefix 0.0.0.0/0 -ErrorAction SilentlyContinue | ` +
		`Select-Object -First 1).NextHop; $o+=[pscustomobject]@{a=$a;ip=$i.IPAddress;idx=$i.InterfaceIndex;gw=$g} } }; ` +
		`ConvertTo-Json @($o) -Compress`

	out, err := runPS(script)
	if err != nil {
		if m.hub != nil {
			m.hub.Logf("ERROR", "ROUTE", "line refresh powershell error: %v", err)
		}
		return
	}
	if out == "" {
		return
	}
	var rows []struct {
		A   string `json:"a"`
		IP  string `json:"ip"`
		Idx int    `json:"idx"`
		GW  string `json:"gw"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		var single struct {
			A   string `json:"a"`
			IP  string `json:"ip"`
			Idx int    `json:"idx"`
			GW  string `json:"gw"`
		}
		if err2 := json.Unmarshal([]byte(out), &single); err2 != nil {
			if m.hub != nil {
				m.hub.Logf("ERROR", "ROUTE", "line refresh json error: %v", err)
			}
			return
		}
		rows = append(rows, single)
	}

	m.mu.Lock()
	seen := make(map[string]bool)
	newOrder := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.IP == "" || net.ParseIP(r.IP) == nil {
			continue
		}
		seen[r.A] = true
		newOrder = append(newOrder, r.A)
		gw := r.GW
		if gw == "" {
			gw = "0.0.0.0"
		}
		if existing, ok := m.lines[r.A]; ok {
			if existing.IP != r.IP || existing.IfIndex != r.Idx || existing.Gateway != gw {
				if m.hub != nil {
					m.hub.Logf("INFO", "ROUTE", "line updated: %s %s (if=%d gw=%s)", r.A, r.IP, r.Idx, gw)
				}
				existing.IP = r.IP
				existing.IfIndex = r.Idx
				existing.Gateway = gw
			}
		} else {
			if m.hub != nil {
				m.hub.Logf("INFO", "ROUTE", "line detected: %s %s (if=%d gw=%s)", r.A, r.IP, r.Idx, gw)
			}
			m.lines[r.A] = &LineInfo{
				Alias:   r.A,
				IP:      r.IP,
				IfIndex: r.Idx,
				Gateway: gw,
			}
		}
	}
	for k := range m.lines {
		if !seen[k] {
			if m.hub != nil {
				m.hub.Logf("WARN", "ROUTE", "line went offline: %s", k)
			}
			delete(m.lines, k)
		}
	}
	ordered := make([]string, 0, len(lineNames))
	for _, name := range lineNames {
		if _, ok := m.lines[name]; ok {
			ordered = append(ordered, name)
		}
	}
	if len(ordered) == 0 {
		ordered = newOrder
	}
	m.order = ordered
	m.mu.Unlock()

	m.ensureRoutes()
}

func (m *LineManager) ensureRoutes() {
	m.mu.RLock()
	if len(m.order) < 2 {
		note := "Only one line online"
		if len(m.order) == 0 {
			note = "No dual lines detected"
		}
		m.mu.RUnlock()
		m.mu.Lock()
		m.routeOk = false
		m.routeNote = note
		m.mu.Unlock()
		return
	}
	var cmds []string
	for _, alias := range m.order {
		li := m.lines[alias]
		metric := 50
		if alias == "Broadband Connection" {
			metric = 1
		}
		for _, prefix := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
			cmds = append(cmds, fmt.Sprintf(
				"if(-not (Get-NetRoute -DestinationPrefix %s -InterfaceIndex %d -ErrorAction SilentlyContinue)){ "+
					"New-NetRoute -DestinationPrefix %s -InterfaceIndex %d -NextHop %s -RouteMetric %d -PolicyStore ActiveStore -ErrorAction SilentlyContinue | Out-Null }",
				prefix, li.IfIndex, prefix, li.IfIndex, li.Gateway, metric,
			))
		}
	}
	m.mu.RUnlock()

	_, err := runPS(strings.Join(cmds, "; "))
	m.mu.Lock()
	prev := m.routeOk
	if err != nil {
		m.routeOk = false
		m.routeNote = "Route error: " + err.Error()
		m.mu.Unlock()
		if m.hub != nil {
			m.hub.Logf("ERROR", "ROUTE", "ensureRoutes failed: %v", err)
		}
		return
	}
	m.routeOk = true
	m.routeNote = "Both lines routed"
	m.mu.Unlock()
	if !prev && m.hub != nil {
		m.hub.Logf("INFO", "ROUTE", "Split routes /1 verified on Wi-Fi + Broadband Connection (ActiveStore)")
	}
}

func (m *LineManager) StartLoops() {
	m.Refresh()
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for range t.C {
			m.Refresh()
		}
	}()
	go func() {
		t := time.NewTicker(1 * time.Second)
		defer t.Stop()
		for now := range t.C {
			var wifiBps, pppoeBps int64
			m.mu.RLock()
			for alias, li := range m.lines {
				curRx := li.RxBytes.Load()
				deltaRx := curRx - li.LastRxBytes
				if deltaRx < 0 {
					deltaRx = 0
				}
				li.LastRxBytes = curRx
				li.RxBps.Store(deltaRx)

				curTx := li.TxBytes.Load()
				deltaTx := curTx - li.LastTxBytes
				if deltaTx < 0 {
					deltaTx = 0
				}
				li.LastTxBytes = curTx
				li.TxBps.Store(deltaTx)

				if alias == "Wi-Fi" {
					wifiBps = deltaRx
				} else if alias == "Broadband Connection" {
					pppoeBps = deltaRx
				}
			}
			m.mu.RUnlock()

			sample := SpeedSample{
				Ts:       now.Format("15:04:05"),
				WifiBps:  wifiBps,
				PppoeBps: pppoeBps,
				TotalBps: wifiBps + pppoeBps,
			}
			m.histMu.Lock()
			if len(m.history) >= 60 {
				copy(m.history, m.history[1:])
				m.history[len(m.history)-1] = sample
			} else {
				m.history = append(m.history, sample)
			}
			m.histMu.Unlock()
		}
	}()
}

func (m *LineManager) PickNext() *LineInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.order) == 0 {
		return nil
	}
	if m.mode == "wifi" {
		if li, ok := m.lines["Wi-Fi"]; ok {
			return li
		}
	}
	if m.mode == "pppoe" {
		if li, ok := m.lines["Broadband Connection"]; ok {
			return li
		}
	}
	idx := m.rr.Add(1) - 1
	return m.lines[m.order[idx%uint64(len(m.order))]]
}

func (m *LineManager) OtherLine(excludeAlias string) *LineInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.mode != "dual" {
		return nil
	}
	for _, alias := range m.order {
		if alias != excludeAlias {
			return m.lines[alias]
		}
	}
	return nil
}

func (m *LineManager) History() []SpeedSample {
	m.histMu.RLock()
	defer m.histMu.RUnlock()
	out := make([]SpeedSample, len(m.history))
	copy(out, m.history)
	return out
}

type LineSnapshot struct {
	Alias       string `json:"alias"`
	IP          string `json:"ip"`
	IfIndex     int    `json:"ifIndex"`
	Gateway     string `json:"gateway"`
	RxBytes     int64  `json:"rxBytes"`
	TxBytes     int64  `json:"txBytes"`
	RxBps       int64  `json:"rxBps"`
	TxBps       int64  `json:"txBps"`
	Dials       int64  `json:"dials"`
	DialOk      int64  `json:"dialOk"`
	DialErrors  int64  `json:"dialErrors"`
	FallbackOk  int64  `json:"fallbackOk"`
	AvgDialMs   int64  `json:"avgDialMs"`
	ActiveConns int64  `json:"activeConns"`
}

func (m *LineManager) Snapshot() (map[string]LineSnapshot, bool, string, bool, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]LineSnapshot, len(m.lines))
	for alias, li := range m.lines {
		var avgMs int64
		if cnt := li.LatencyCnt.Load(); cnt > 0 {
			avgMs = li.LatencySum.Load() / cnt
		}
		out[alias] = LineSnapshot{
			Alias:       alias,
			IP:          li.IP,
			IfIndex:     li.IfIndex,
			Gateway:     li.Gateway,
			RxBytes:     li.RxBytes.Load(),
			TxBytes:     li.TxBytes.Load(),
			RxBps:       li.RxBps.Load(),
			TxBps:       li.TxBps.Load(),
			Dials:       li.Dials.Load(),
			DialOk:      li.DialOk.Load(),
			DialErrors:  li.DialErrors.Load(),
			FallbackOk:  li.FallbackOk.Load(),
			AvgDialMs:   avgMs,
			ActiveConns: li.ActiveConns.Load(),
		}
	}
	dualActive := m.mode == "dual" && len(m.order) >= 2 && m.routeOk
	return out, m.routeOk, m.routeNote, dualActive, m.mode
}
