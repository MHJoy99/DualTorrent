package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"
)

func openBrowser(u string) {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	_ = cmd.Start()
}

func defaultSaveDir() string {
	if fi, err := os.Stat(`D:\Downloads`); err == nil && fi.IsDir() {
		return `D:\Downloads\DualTorrent`
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "Downloads", "DualTorrent")
	}
	return filepath.Join(".", "downloads")
}

func alreadyRunning(addr string) bool {
	client := http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Get("http://" + addr + "/api/state")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18280", "local HTTP server listen address")
	saveDir := flag.String("dir", defaultSaveDir(), "directory to store torrent data")
	noBrowser := flag.Bool("no-browser", false, "do not open browser automatically")
	allowUTP := flag.Bool("utp", false, "enable uTP (off by default so all peer traffic bonds over dual TCP)")
	maxConns := flag.Int("conns", 250, "max established peer connections per torrent")
	flag.Parse()

	// Single-instance polish: clicking Start Menu shortcut again opens the existing UI
	if alreadyRunning(*addr) {
		if !*noBrowser {
			openBrowser(fmt.Sprintf("http://%s/", *addr))
		}
		return
	}

	if err := os.MkdirAll(*saveDir, 0o755); err != nil {
		log.Fatalf("failed to create save dir %s: %v", *saveDir, err)
	}

	exeDir, _ := os.Executable()
	logFile := filepath.Join(filepath.Dir(exeDir), "dualtorrent.log")
	hub := NewLogHub(2500, logFile)
	defer hub.Close()
	log.SetFlags(0)
	log.SetOutput(stdLogWriter{hub: hub})

	hub.Logf("INFO", "SYS", "Starting DualTorrent v2 (addr=%s saveDir=%s dualTCP=%v maxConns=%d)",
		*addr, *saveDir, !*allowUTP, *maxConns)

	lm := NewLineManager(hub)
	lm.StartLoops()

	dualDialer := NewDualTCPDialer(lm, hub)

	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = *saveDir
	cfg.DisableIPv6 = true
	cfg.DisableUTP = !*allowUTP
	cfg.DialForPeerConns = false
	cfg.AcceptPeerConnections = true
	cfg.HTTPDialContext = dualDialer.DialContext
	cfg.EstablishedConnsPerTorrent = *maxConns
	cfg.HalfOpenConnsPerTorrent = 100
	cfg.TotalHalfOpenConns = 200
	cfg.TorrentPeersLowWater = 100
	cfg.TorrentPeersHighWater = 800
	cfg.MinDialTimeout = 2 * time.Second
	cfg.NominalDialTimeout = 5 * time.Second
	cfg.DisableAcceptRateLimiting = true
	cfg.PieceHashersPerTorrent = 4 // saturate multi-core CPU hashing at 100+ MB/s
	cfg.MaxAllocPeerRequestDataPerConn = 8 << 20
	cfg.DropDuplicatePeerIds = true
	cfg.DropMutuallyCompletePeers = true
	cfg.Seed = false
	cfg.Slogger = NewSlogBridge(hub)
	// 2 MB/s upload headroom keeps tit-for-tat unchoking & ACKs fast without flooding uplink
	cfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(2<<20), 4<<20)

	cl, err := torrent.NewClient(cfg)
	if err != nil {
		hub.Logf("ERROR", "SYS", "failed to create torrent client: %v", err)
		os.Exit(1)
	}
	cl.AddDialer(dualDialer)

	sessions := NewSessionStore(filepath.Join(filepath.Dir(exeDir), "sessions.json"))
	quitCh := make(chan struct{})
	srv := NewServer(cl, lm, dualDialer, hub, sessions, *addr, *saveDir, quitCh)
	// Restore saved magnets from previous run automatically
	for _, sess := range sessions.List() {
		if sess.Magnet != "" {
			if t, err := cl.AddMagnet(sess.Magnet); err == nil {
				srv.registerTorrent(t, false)
				hub.Logf("INFO", "TORRENT", "Restored session: %s (%s)", sess.Name, sess.InfoHash[:min(12, len(sess.InfoHash))])
			}
		}
	}
	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		hub.Logf("INFO", "SYS", "DualTorrent UI ready at http://%s (log file: %s)", *addr, logFile)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			hub.Logf("ERROR", "SYS", "http server error: %v", err)
			os.Exit(1)
		}
	}()

	if !*noBrowser {
		go func() {
			time.Sleep(450 * time.Millisecond)
			openBrowser(fmt.Sprintf("http://%s/", *addr))
		}()
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	select {
	case <-sigCh:
		hub.Logf("INFO", "SYS", "Shutting down (signal)...")
	case <-quitCh:
		hub.Logf("INFO", "SYS", "Shutting down (quit API)...")
	}

	_ = httpSrv.Close()
	cl.Close()
	hub.Logf("INFO", "SYS", "DualTorrent stopped cleanly.")
}
