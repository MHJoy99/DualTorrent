using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Net.Http;
using System.Text;
using System.Text.Json;
using System.Threading.Tasks;

namespace DualTorrentControl
{
    public sealed class LineInfo
    {
        public string Alias { get; set; } = "";
        public string Ip { get; set; } = "";
        public long RxBytes { get; set; }
        public long TxBytes { get; set; }
        public long RxBps { get; set; }
        public long ActiveConns { get; set; }
    }

    public sealed class SpeedPoint
    {
        public long Wifi { get; set; }
        public long Pppoe { get; set; }
        public long Total { get; set; }
    }

    public sealed class TorrentFileItem
    {
        public int Index { get; set; }
        public string Name { get; set; } = "";
        public long Length { get; set; }
        public long BytesCompleted { get; set; }
        public bool IsVideo { get; set; }
    }

    public sealed class TorrentItem
    {
        public string InfoHash { get; set; } = "";
        public string Name { get; set; } = "";
        public bool GotInfo { get; set; }
        public bool Paused { get; set; }
        public long Length { get; set; }
        public long BytesCompleted { get; set; }
        public long DlBps { get; set; }
        public long EtaSec { get; set; }
        public int ActivePeers { get; set; }
        public int TotalPeers { get; set; }
        public int ConnectedSeeders { get; set; }
        public int PrimaryVideoIdx { get; set; } = -1;
        public List<TorrentFileItem> Files { get; set; } = new();
    }

    public sealed class LibraryEntry
    {
        public string Name { get; set; } = "";
        public string RelPath { get; set; } = "";
        public string FullPath { get; set; } = "";
        public string Ext { get; set; } = "";
        public long Size { get; set; }
        public string ModTime { get; set; } = "";
        public bool IsVideo { get; set; }
        public string ProbeText { get; set; } = "";
    }

    public sealed class LogRow
    {
        public long Id { get; set; }
        public string Ts { get; set; } = "";
        public string Level { get; set; } = "";
        public string Cat { get; set; } = "";
        public string Msg { get; set; } = "";
    }

    public sealed class EngineState
    {
        public bool Online { get; set; }
        public string SaveDir { get; set; } = @"D:\Downloads\DualTorrent";
        public bool RouteOk { get; set; }
        public string RouteNote { get; set; } = "Offline";
        public bool DualActive { get; set; }
        public string Mode { get; set; } = "dual";
        public long UptimeSec { get; set; }
        public int ListenPort { get; set; }
        public long DiskFree { get; set; }
        public long DiskTotal { get; set; }
        public string EngineVersion { get; set; } = "libtorrent 2.1.3";
        public long PeakBps { get; set; }
        public long TotalTorrentBps { get; set; }
        public long UploadLimit { get; set; } = 4 * 1024 * 1024;
        public long LibrarySize { get; set; }
        public LineInfo Wifi { get; set; } = new();
        public LineInfo Broadband { get; set; } = new();
        public List<SpeedPoint> History { get; set; } = new();
        public List<TorrentItem> Torrents { get; set; } = new();
        public List<LibraryEntry> Library { get; set; } = new();
        public int ErrorCount { get; set; }
        public int WarnCount { get; set; }
    }

    public sealed class ApiClient
    {
        public const string BaseUrl = "http://127.0.0.1:18280";
        private static readonly HttpClient Http = new() { Timeout = TimeSpan.FromSeconds(3) };

        public static string RootDir { get; } = ResolveRootDir();
        public static string PythonW => Path.Combine(RootDir, "venv", "Scripts", "pythonw.exe");
        public static string EngineScript => Path.Combine(RootDir, "dualtorrent_v3.py");
        public static string IconPath => Path.Combine(RootDir, "assets", "dualtorrent.ico");
        public static string LogFile => Path.Combine(RootDir, "dualtorrent.log");

        private static string ResolveRootDir()
        {
            var dir = AppContext.BaseDirectory;
            // If running from E:\DualTorrent\app\, parent is E:\DualTorrent
            var parent = Directory.GetParent(dir.TrimEnd(Path.DirectorySeparatorChar));
            if (parent != null && File.Exists(Path.Combine(parent.FullName, "dualtorrent_v3.py")))
                return parent.FullName;
            if (File.Exists(Path.Combine(dir, "dualtorrent_v3.py")))
                return dir;
            return @"E:\DualTorrent";
        }

        public async Task<EngineState> GetStateAsync()
        {
            try
            {
                var json = await Http.GetStringAsync(BaseUrl + "/api/state");
                using var doc = JsonDocument.Parse(json);
                var root = doc.RootElement;
                var st = new EngineState
                {
                    Online = true,
                    SaveDir = Str(root, "saveDir", @"D:\Downloads\DualTorrent"),
                    RouteOk = Bool(root, "routeOk"),
                    RouteNote = Str(root, "routeNote", ""),
                    DualActive = Bool(root, "dualActive"),
                    Mode = Str(root, "mode", "dual"),
                    UptimeSec = Long(root, "uptimeSec"),
                    ListenPort = (int)Long(root, "listenPort"),
                    DiskFree = Long(root, "diskFree"),
                    DiskTotal = Long(root, "diskTotal"),
                    EngineVersion = Str(root, "goVersion", "libtorrent 2.1.3"),
                    PeakBps = Long(root, "peakBps"),
                    TotalTorrentBps = Long(root, "totalTorrentBps"),
                    UploadLimit = root.TryGetProperty("uploadLimit", out var ul) ? ul.GetInt64() : 4 * 1024 * 1024,
                    LibrarySize = Long(root, "librarySize"),
                };
                if (root.TryGetProperty("logCounts", out var lc))
                {
                    st.ErrorCount = (int)Long(lc, "ERROR");
                    st.WarnCount = (int)Long(lc, "WARN");
                }
                if (root.TryGetProperty("lines", out var lines))
                {
                    if (lines.TryGetProperty("Wi-Fi", out var w)) st.Wifi = ParseLine(w, "Wi-Fi");
                    if (lines.TryGetProperty("Broadband Connection", out var b)) st.Broadband = ParseLine(b, "Broadband");
                }
                if (root.TryGetProperty("history", out var hist) && hist.ValueKind == JsonValueKind.Array)
                {
                    foreach (var el in hist.EnumerateArray())
                        st.History.Add(new SpeedPoint { Wifi = Long(el, "wifi"), Pppoe = Long(el, "pppoe"), Total = Long(el, "total") });
                }
                if (root.TryGetProperty("torrents", out var tors) && tors.ValueKind == JsonValueKind.Array)
                {
                    foreach (var el in tors.EnumerateArray())
                    {
                        var ti = new TorrentItem
                        {
                            InfoHash = Str(el, "infoHash"),
                            Name = Str(el, "name"),
                            GotInfo = Bool(el, "gotInfo"),
                            Paused = Bool(el, "paused"),
                            Length = Long(el, "length"),
                            BytesCompleted = Long(el, "bytesCompleted"),
                            DlBps = Long(el, "dlBps"),
                            EtaSec = Long(el, "etaSec"),
                            ActivePeers = (int)Long(el, "activePeers"),
                            TotalPeers = (int)Long(el, "totalPeers"),
                            ConnectedSeeders = (int)Long(el, "connectedSeeders"),
                            PrimaryVideoIdx = el.TryGetProperty("primaryVideoIdx", out var pvi) ? pvi.GetInt32() : -1,
                        };
                        if (el.TryGetProperty("files", out var fs) && fs.ValueKind == JsonValueKind.Array)
                        {
                            foreach (var f in fs.EnumerateArray())
                            {
                                ti.Files.Add(new TorrentFileItem
                                {
                                    Index = (int)Long(f, "index"),
                                    Name = Str(f, "name"),
                                    Length = Long(f, "length"),
                                    BytesCompleted = Long(f, "bytesCompleted"),
                                    IsVideo = Bool(f, "isVideo"),
                                });
                            }
                        }
                        st.Torrents.Add(ti);
                    }
                }
                if (root.TryGetProperty("library", out var lib) && lib.ValueKind == JsonValueKind.Array)
                {
                    foreach (var el in lib.EnumerateArray())
                    {
                        st.Library.Add(new LibraryEntry
                        {
                            Name = Str(el, "name"),
                            RelPath = Str(el, "relPath"),
                            FullPath = Str(el, "fullPath"),
                            Ext = Str(el, "ext"),
                            Size = Long(el, "size"),
                            ModTime = Str(el, "modTime"),
                            IsVideo = Bool(el, "isVideo"),
                            ProbeText = Str(el, "probeText"),
                        });
                    }
                }
                return st;
            }
            catch
            {
                return new EngineState { Online = false, RouteNote = "Engine stopped" };
            }
        }

        public async Task<List<LogRow>> GetLogsAsync(int limit = 160)
        {
            var list = new List<LogRow>();
            try
            {
                var json = await Http.GetStringAsync($"{BaseUrl}/api/logs?limit={limit}");
                using var doc = JsonDocument.Parse(json);
                if (doc.RootElement.TryGetProperty("entries", out var arr) && arr.ValueKind == JsonValueKind.Array)
                {
                    foreach (var el in arr.EnumerateArray())
                    {
                        list.Add(new LogRow
                        {
                            Id = Long(el, "id"),
                            Ts = Str(el, "ts"),
                            Level = Str(el, "level"),
                            Cat = Str(el, "cat"),
                            Msg = Str(el, "msg"),
                        });
                    }
                }
            }
            catch { }
            return list;
        }

        public async Task<bool> PostJsonAsync(string path, object payload)
        {
            try
            {
                var body = JsonSerializer.Serialize(payload);
                using var content = new StringContent(body, Encoding.UTF8, "application/json");
                using var resp = await Http.PostAsync(BaseUrl + path, content);
                return resp.IsSuccessStatusCode;
            }
            catch { return false; }
        }

        public static void StartEngine()
        {
            try
            {
                var exe = File.Exists(PythonW) ? PythonW : "pythonw.exe";
                if (!File.Exists(EngineScript)) return;
                var psi = new ProcessStartInfo
                {
                    FileName = exe,
                    Arguments = $"\"{EngineScript}\" --no-browser",
                    WorkingDirectory = RootDir,
                    UseShellExecute = true,
                    CreateNoWindow = true,
                };
                Process.Start(psi);
            }
            catch { }
        }

        public async Task StopEngineAsync()
        {
            await PostJsonAsync("/api/quit", new { });
        }

        public async Task RestartEngineAsync()
        {
            await StopEngineAsync();
            await Task.Delay(1400);
            StartEngine();
        }

        public static void OpenWebUi()
        {
            try { Process.Start(new ProcessStartInfo(BaseUrl + "/") { UseShellExecute = true }); } catch { }
        }

        public static void OpenDownloads(string dir)
        {
            try
            {
                if (!Directory.Exists(dir)) Directory.CreateDirectory(dir);
                Process.Start(new ProcessStartInfo("explorer.exe", $"\"{dir}\"") { UseShellExecute = true });
            }
            catch { }
        }

        public static string FmtBytes(long b)
        {
            if (b <= 0) return "0 B";
            string[] u = { "B", "KB", "MB", "GB", "TB" };
            double v = b;
            int i = 0;
            while (v >= 1024 && i < u.Length - 1) { v /= 1024; i++; }
            return (v >= 100 ? v.ToString("0") : v.ToString(i == 0 ? "0" : "0.00")) + " " + u[i];
        }

        public static string FmtSpeed(long bps) => $"{Math.Max(0, bps) / 1048576.0:0.00} MB/s";
        public static string FmtMbps(long bps) => $"{Math.Max(0, bps) * 8.0 / 1e6:0} Mbps";
        public static string FmtEta(long s)
        {
            if (s <= 0) return "—";
            if (s < 60) return $"{s}s";
            var m = s / 60;
            var r = s % 60;
            return m < 60 ? $"{m}m {r}s" : $"{m / 60}h {m % 60}m";
        }

        private static LineInfo ParseLine(JsonElement e, string alias) => new()
        {
            Alias = alias,
            Ip = Str(e, "ip"),
            RxBytes = Long(e, "rxBytes"),
            TxBytes = Long(e, "txBytes"),
            RxBps = Long(e, "rxBps"),
            ActiveConns = Long(e, "activeConns"),
        };

        private static string Str(JsonElement e, string k, string def = "") =>
            e.TryGetProperty(k, out var v) && v.ValueKind == JsonValueKind.String ? (v.GetString() ?? def) : def;
        private static bool Bool(JsonElement e, string k) =>
            e.TryGetProperty(k, out var v) && (v.ValueKind == JsonValueKind.True || (v.ValueKind == JsonValueKind.False ? false : false));
        private static long Long(JsonElement e, string k) =>
            e.TryGetProperty(k, out var v) && v.TryGetInt64(out var n) ? n : 0;
    }
}
