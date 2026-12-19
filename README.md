<p align="center">
  <img src="assets/banner.svg" alt="DualTorrent — Dual-ISP Live Seekable Torrent Streamer for Windows &amp; PotPlayer" width="100%" />
</p>

<h1 align="center">DualTorrent</h1>

<p align="center">
  <b>Bond two internet lines (Wi-Fi + Broadband/PPPoE) to download and live-stream magnets &amp; <code>.torrent</code> files straight into PotPlayer with instant seeking.</b>
</p>

<p align="center">
  <a href="https://github.com/MHJoy99/DualTorrent/releases/latest"><img src="https://img.shields.io/github/v/release/MHJoy99/DualTorrent?style=flat-square&color=0284c7" alt="Latest Release" /></a>
  <img src="https://img.shields.io/badge/Go-1.26+-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+" />
  <img src="https://img.shields.io/badge/Platform-Windows%2010%2F11-0d9488?style=flat-square&logo=windows&logoColor=white" alt="Windows" />
  <img src="https://img.shields.io/badge/License-MIT-4f46e5?style=flat-square" alt="MIT License" />
  <img src="https://img.shields.io/badge/Zero-Dependencies-059669?style=flat-square" alt="Zero Dependencies" />
</p>

---

## Why DualTorrent?

Normal torrent clients (qBittorrent, TorrServer, WebTorrent) bind outgoing peer traffic to **one default internet route**, leaving your second connection idle.

**DualTorrent** is a single, local-first Go executable that:
- **Splits outgoing BitTorrent TCP & HTTP webseed connections 50/50** across both `Wi-Fi` and `Broadband Connection` (PPPoE) using Windows `/1` ActiveStore routes — **no drivers, no virtual adapters, no VPN**.
- **Streams immediately via HTTP `206 Partial Content`** with piece-prioritized seeking (`SetResponsive()`), a **64 MB read-ahead window**, and **4 MB head/tail pinning** (so MP4 `moov` atoms and MKV Cues seek cleanly in PotPlayer).
- **Gives you a full live Dev Console** in the browser (`http://127.0.0.1:18280/`): real-time SSE logs, per-peer ISP line badges, live 60-second dual-line throughput chart, animated topology flow, interactive piece heatmap, and a persistent downloaded library with thumbnails & one-click delete.

<p align="center">
  <img src="assets/architecture.svg" alt="DualTorrent Dual-ISP Architecture Diagram" width="100%" />
</p>

---

## Features

| Feature | Details |
|---|---|
| **True Dual-ISP TCP Bonding** | Round-robin outgoing sockets bound directly to each adapter's IPv4 address (`Wi-Fi` + `Broadband Connection`), with automatic fallback on local route errors (`WSAENETUNREACH` / `10051`). |
| **Live Mode Switcher** | Toggle **Dual 50/50**, **Wi-Fi only**, or **Broadband only** in real time from the header. |
| **Instant Seekable Streaming** | Pins the first 4 MB + last 4 MB of video files immediately, cancels stale read-ahead on seek, and serves HTTP Range (`206`) at `http://127.0.0.1:18280/stream/<hash>/<index>/<file>`. |
| **PotPlayer Ready** | One-click launch per video file, `.dpl` playlist generation for multi-file season packs, and optional auto-open when metadata resolves. Stream URLs also work in VLC and mpv. |
| **Full Dev Console (` ` `)** | Real-time SSE log stream (`DEBUG` / `INFO` / `WARN` / `ERROR`, category filters, search, export `.log`), live Peers table with ISP line badge, live HTTP Range / seek feed, raw Engine JSON inspector, and System Health. |
| **Downloaded Library** | Persists across restarts. Grid & List views, search, filter (`All` / `Videos` / `Other`), sort, auto-extracted `ffmpeg` thumbnails, `ffprobe` resolution/codec/duration badges, **Show in Explorer**, **Copy path**, single/bulk/all **Delete** with frosted confirmation modals. |
| **Session Restore** | Saves active magnets to `sessions.json` so restarting DualTorrent automatically picks up where you left off. |
| **High-Throughput Tuning** | 250 max established peers/torrent, 100 half-open, 800 peer reserve, 4 parallel piece hashers, 8 MB request buffer, automatic public tracker boost. |
| **Single-Instance & Portable** | One compiled `.exe` with embedded UI & SVG assets. Clicking the Start Menu shortcut while running simply opens the existing UI. |

---

## Real-World Benchmark Scoreboard

Same PC, same Dual-ISP lines (`Wi-Fi` + `Broadband/PPPoE`), same 28-second window against a real 57-seeder NAT-heavy swarm:

| Engine | Total (28 s) | Avg Speed | Peak Speed | Connected Peers (Seeds) | ISP Split |
|---|---|---|---|---|---|
| **`aria2c` BT** (control) | `0 MB` | `0.00 MB/s` | `0.00 MB/s` | `0` *(stuck in FileAlloc 50%)* | 1 line |
| **DualTorrent v2.5** (Go `anacrolix/torrent`) | — | `3.06 MB/s` | `7.80 MB/s` | `4–9` | skewed |
| **`libtorrent 2.1` Single** (1 line) | `294.26 MB` | `10.51 MB/s` | `12.87 MB/s` (`108 Mbps`) | `25` (`22` seeds) | 1 line |
| **`libtorrent 2.1` Dual-IF (v3.0 Winner)** | **`329.78 MB`** | **`11.78 MB/s`** | **`16.65 MB/s` (`140 Mbps`)** | **`22` (`21` seeds)** | **Native Dual-IF (TCP+uTP)** |
| **`libtorrent 2.1` Dual-Session** (2 IPs) | `331.05 MB` | `11.81 MB/s` | `14.38 MB/s` (`121 Mbps`) | `23 + 22` (`110` unique IPs) | `160 MB / 171 MB` (48% / 52%) |

**Why v3.0 uses `libtorrent 2.1` Dual-IF:** ~**4–5× faster** and **5× more seeders** than Go `anacrolix/torrent`, zero duplicate disk writes (unlike Dual-Session), true per-socket ISP telemetry via `peer_info.local_endpoint`, and instant PotPlayer `HTTP 206` seeking via `set_piece_deadline(0)` + direct SSD reads (`HEAD 0.07 s`, `MID 0.02 s`, `TAIL 0.02 s`).

---

## Quick Start (One-Click for Windows)

### Option A — DualTorrent v3.0 LT (Recommended, Fastest — `libtorrent 2.1`)
Requires Python 3.10+ on Windows (optional: `ffmpeg`/`ffprobe` in `PATH` for thumbnails & codec badges).

```powershell
git clone https://github.com/MHJoy99/DualTorrent.git
cd DualTorrent
python -m venv venv
.\venv\Scripts\pip install libtorrent
.\Start` DualTorrent` v3.bat
```

### Option B — Single-File Go Binary (v2.5, Zero Python Required)
1. Download `dualtorrent.exe` from the [Latest Release](https://github.com/MHJoy99/DualTorrent/releases/latest).
2. Double-click `dualtorrent.exe`.
3. Your browser opens **`http://127.0.0.1:18280/`** automatically.

### Option B — Build from Source
Requirements: **Go 1.24+** on Windows 10/11 (optional: `ffmpeg`/`ffprobe` in `PATH` for video thumbnails & codec badges).

```powershell
git clone https://github.com/MHJoy99/DualTorrent.git
cd DualTorrent
.\Build` DualTorrent.bat
.\Start` DualTorrent.bat
```

Or directly via Go:
```powershell
go build -ldflags "-H=windowsgui -s -w" -o dualtorrent.exe .
.\dualtorrent.exe
```

---

## Command-Line Flags

| Flag | Default | Description |
|---|---|---|
| `-addr` | `127.0.0.1:18280` | Local HTTP server & stream listen address |
| `-dir` | `D:\Downloads\DualTorrent` (if `D:\Downloads` exists) else `~\Downloads\DualTorrent` | Directory to store downloaded files |
| `-conns` | `250` | Maximum established peer connections per torrent |
| `-utp` | `false` | Enable uTP (off by default so all peer traffic bonds cleanly over dual TCP) |
| `-no-browser` | `false` | Do not automatically open the web UI on startup |

---

## Keyboard Shortcuts

| Key | Action |
|---|---|
| `` ` `` | Toggle Dev Logs console |
| `Ctrl+K` or `/` | Focus magnet input |
| `?` | Open shortcuts help |
| `Esc` | Close modal / clear library selection |
| Drag & Drop | Drop any `.torrent` file anywhere on the window |

---

## Frequently Asked Questions (FAQ)

### Does DualTorrent really use both internet lines at once?
Yes. On Windows, DualTorrent keeps temporary `/1` ActiveStore split routes (`0.0.0.0/1` and `128.0.0.0/1`) on both interfaces so PPPoE doesn't reject Wi-Fi-bound sockets. Each outgoing TCP peer connection rotates 50/50 between both lines, and every byte is counted directly on the socket wrapper — so the per-line MB/s and dial share shown in the UI are exact measured values.

### Does it modify my network adapters or leave permanent routes?
No. It creates `ActiveStore` routes only (never persistent), touches no drivers or DNS settings, and requires no virtual adapter. Rebooting clears the routes automatically.

### Why isn't a torrent hitting my full combined ISP speed?
BitTorrent speed is bounded by the **swarm's upload capacity**. DualTorrent saturates well-seeded swarms (50+ seeders) across both connections; if a torrent only has 3–10 slow seeders, no client can pull faster than those seeders upload.

### Can I use it with VLC or mpv instead of PotPlayer?
Yes. Click **Copy URL** on any video file and open `http://127.0.0.1:18280/stream/...` in any player that supports HTTP Range seeking.

---

## Privacy & Security

- **100% local-first:** binds only to `127.0.0.1:18280` with no cloud, telemetry, or accounts.
- **No path traversal:** all library play/reveal/delete endpoints validate resolved paths strictly inside the configured download directory.
- **No automated CI workflows** or external CDN dependencies — the UI works completely offline.

---

## License

Released under the [MIT License](LICENSE) © 2026 [MHJoy99](https://github.com/MHJoy99).
