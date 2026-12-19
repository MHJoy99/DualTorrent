using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Linq;
using System.Text;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Shapes;
using System.Windows.Threading;

namespace DualTorrentControl
{
    public partial class PanelWindow : Window
    {
        private readonly ApiClient _api;
        private readonly DispatcherTimer _timer;
        private readonly DispatcherTimer _toastTimer;
        private readonly bool _shotMode;
        private bool _allowClose;
        private bool _busy;
        private EngineState _state = new();
        private List<LogRow> _logs = new();
        private string _activePage = "control";
        private string _lastLibSig = "";
        private string _lastActiveSig = "";

        public event Action<EngineState>? StateUpdated;

        public PanelWindow(ApiClient api, bool shotMode = false)
        {
            InitializeComponent();
            _api = api;
            _shotMode = shotMode;

            _toastTimer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(2.6) };
            _toastTimer.Tick += (_, _) =>
            {
                _toastTimer.Stop();
                ToastText.Visibility = Visibility.Collapsed;
            };

            _timer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(1) };
            _timer.Tick += async (_, _) => await RefreshAsync();
            if (!_shotMode)
            {
                _timer.Start();
                _ = RefreshAsync();
            }
        }

        public void ShowPage(string page)
        {
            _activePage = page;
            if (page == "library") SegLibrary.IsChecked = true;
            else if (page == "activity") SegActivity.IsChecked = true;
            else SegControl.IsChecked = true;

            ApplyPageVisuals(page);

            if (!_shotMode)
            {
                if (!IsVisible) Show();
                if (WindowState == WindowState.Minimized) WindowState = WindowState.Normal;
                Activate();
                _ = RefreshAsync();
            }
        }

        public void ToggleVisibility()
        {
            if (IsVisible && WindowState != WindowState.Minimized) Hide();
            else ShowPage(_activePage);
        }

        public void ForceClose()
        {
            _allowClose = true;
            _timer.Stop();
            Close();
        }

        public void ApplyStateForShot(EngineState st, List<LogRow> logs)
        {
            _state = st;
            _logs = logs;
            RenderState(st);
            RenderLogs(logs);
        }

        protected override void OnClosing(CancelEventArgs e)
        {
            if (!_allowClose)
            {
                e.Cancel = true;
                Hide();
                return;
            }
            base.OnClosing(e);
        }

        private async Task RefreshAsync()
        {
            if (_busy) return;
            _busy = true;
            try
            {
                var st = await _api.GetStateAsync();
                _state = st;
                RenderState(st);
                StateUpdated?.Invoke(st);

                if (_activePage == "activity" && IsVisible)
                {
                    var logs = await _api.GetLogsAsync(160);
                    _logs = logs;
                    RenderLogs(logs);
                }
            }
            finally
            {
                _busy = false;
            }
        }

        private void RenderState(EngineState st)
        {
            if (st.Online)
            {
                var total = Math.Max(st.Wifi.RxBps + st.Broadband.RxBps, st.TotalTorrentBps);
                var ok = st.RouteOk;
                StatusPill.Background = new SolidColorBrush(Color.FromArgb(0x22, ok ? (byte)0x05 : (byte)0xD9, ok ? (byte)0x96 : (byte)0x77, ok ? (byte)0x69 : (byte)0x06));
                var dotColor = ok ? Color.FromRgb(0x05, 0x96, 0x69) : Color.FromRgb(0xD9, 0x77, 0x06);
                PillDot.Fill = new SolidColorBrush(dotColor);
                PillHalo.Fill = new SolidColorBrush(dotColor);
                PillText.Foreground = new SolidColorBrush(ok ? Color.FromRgb(0x04, 0x78, 0x57) : Color.FromRgb(0xB4, 0x53, 0x09));
                PillText.Text = st.DualActive ? "Dual-IF Live" : (ok ? "Online" : "Single Line");

                HeroSpeed.Text = $"{ApiClient.FmtSpeed(total)} · {ApiClient.FmtMbps(total)}";
                var totalPeers = st.Torrents.Sum(t => t.ActivePeers);
                var totalSeeds = st.Torrents.Sum(t => t.ConnectedSeeders);
                HeroMeta.Text = $"Peak {ApiClient.FmtSpeed(st.PeakBps)} · {totalPeers} peers ({totalSeeds} seeds) · D: {ApiClient.FmtBytes(st.DiskFree)} free";
                EngineToggleBtn.Content = "Stop Engine";
                EngineToggleBtn.Style = (Style)Application.Current.Resources["DangerBtn"];
            }
            else
            {
                StatusPill.Background = new SolidColorBrush(Color.FromArgb(0x20, 0x64, 0x74, 0x8B));
                PillDot.Fill = new SolidColorBrush(Color.FromRgb(0x64, 0x74, 0x8B));
                PillHalo.Fill = new SolidColorBrush(Color.FromRgb(0x94, 0xA3, 0xB8));
                PillText.Foreground = new SolidColorBrush(Color.FromRgb(0x47, 0x55, 0x69));
                PillText.Text = "Engine Stopped";
                HeroSpeed.Text = "Offline";
                HeroMeta.Text = "Click Start Engine to resume Dual-ISP streaming";
                EngineToggleBtn.Content = "Start Engine";
                EngineToggleBtn.Style = (Style)Application.Current.Resources["PrimaryBtn"];
            }

            WifiIp.Text = string.IsNullOrEmpty(st.Wifi.Ip) ? "offline" : st.Wifi.Ip;
            WifiSpeed.Text = ApiClient.FmtSpeed(st.Wifi.RxBps);
            WifiMeta.Text = $"{ApiClient.FmtMbps(st.Wifi.RxBps)} · {ApiClient.FmtBytes(st.Wifi.RxBytes)} rx · {st.Wifi.ActiveConns} live";

            BbIp.Text = string.IsNullOrEmpty(st.Broadband.Ip) ? "offline" : st.Broadband.Ip;
            BbSpeed.Text = ApiClient.FmtSpeed(st.Broadband.RxBps);
            BbMeta.Text = $"{ApiClient.FmtMbps(st.Broadband.RxBps)} · {ApiClient.FmtBytes(st.Broadband.RxBytes)} rx · {st.Broadband.ActiveConns} live";

            GraphPeak.Text = $"Peak {ApiClient.FmtSpeed(st.PeakBps)} ({ApiClient.FmtMbps(st.PeakBps)})";
            DrawSpark(st.History);

            ModeDual.IsChecked = st.Mode == "dual";
            ModeWifi.IsChecked = st.Mode == "wifi";
            ModeBb.IsChecked = st.Mode == "pppoe";

            if (st.UploadLimit == 0)
            {
                SeedBoostBtn.Content = "UNLIMITED";
                SeedBoostBtn.Style = (Style)Application.Current.Resources["PrimaryBtn"];
                UploadCapSub.Text = "Seed Boost ON — uploading at full line speed";
            }
            else
            {
                SeedBoostBtn.Content = $"{st.UploadLimit / 1048576.0:0} MB/s";
                SeedBoostBtn.Style = (Style)Application.Current.Resources["SoftBtn"];
                UploadCapSub.Text = $"Capped at {st.UploadLimit / 1048576.0:0.#} MB/s to keep downloads snappy";
            }

            PortText.Text = st.ListenPort > 0 ? $"port {st.ListenPort}" : "port —";
            ActiveHeader.Text = $"ACTIVE DOWNLOADS ({st.Torrents.Count})";
            RenderActiveTorrents(st.Torrents);

            LibSub.Text = $"{st.Library.Count} file(s) · {ApiClient.FmtBytes(st.LibrarySize)} in {st.SaveDir}";
            RenderLibrary(st.Library);

            LogSummary.Text = $"{st.ErrorCount} ERROR · {st.WarnCount} WARN · {(st.Online ? "live" : "offline")}";
            SysEngine.Text = st.EngineVersion;
            SysDisk.Text = $"{ApiClient.FmtBytes(st.DiskFree)}";
            SysUptime.Text = st.Online ? FormatUptime(st.UptimeSec) : "—";
        }

        private void DrawSpark(List<SpeedPoint> hist)
        {
            SparkCanvas.Children.Clear();
            var w = SparkCanvas.ActualWidth > 10 ? SparkCanvas.ActualWidth : 444;
            var h = SparkCanvas.ActualHeight > 10 ? SparkCanvas.ActualHeight : 48;
            if (hist.Count < 2)
            {
                var flat = new Line { X1 = 0, Y1 = h - 4, X2 = w, Y2 = h - 4, Stroke = new SolidColorBrush(Color.FromArgb(0x28, 0x0F, 0x17, 0x2A)), StrokeThickness = 1 };
                SparkCanvas.Children.Add(flat);
                return;
            }
            var max = Math.Max(2L * 1048576, hist.Max(x => Math.Max(x.Total, x.Wifi + x.Pppoe))) * 1.1;
            DrawLine(hist.Select(p => (double)p.Wifi).ToList(), max, w, h, Color.FromRgb(0x02, 0x84, 0xC7), 1.6);
            DrawLine(hist.Select(p => (double)p.Pppoe).ToList(), max, w, h, Color.FromRgb(0x0D, 0x94, 0x88), 1.6);
            DrawLine(hist.Select(p => (double)Math.Max(p.Total, p.Wifi + p.Pppoe)).ToList(), max, w, h, Color.FromRgb(0x4F, 0x46, 0xE5), 2.1);
        }

        private void DrawLine(List<double> vals, double max, double w, double h, Color color, double stroke)
        {
            var pts = new PointCollection();
            for (int i = 0; i < vals.Count; i++)
            {
                var x = (i / (double)(vals.Count - 1)) * w;
                var y = h - 3 - (vals[i] / max) * (h - 6);
                pts.Add(new Point(x, y));
            }
            SparkCanvas.Children.Add(new Polyline
            {
                Points = pts,
                Stroke = new SolidColorBrush(color),
                StrokeThickness = stroke,
                StrokeLineJoin = PenLineJoin.Round,
            });
        }

        private void RenderActiveTorrents(List<TorrentItem> items)
        {
            var sig = string.Join("|", items.Select(t => $"{t.InfoHash}:{t.BytesCompleted}/{t.Length}:{t.DlBps}:{t.Paused}:{t.ActivePeers}"));
            if (sig == _lastActiveSig) return;
            _lastActiveSig = sig;
            ActiveList.Children.Clear();

            if (items.Count == 0)
            {
                ActiveList.Children.Add(new TextBlock
                {
                    Text = "No active torrents — paste a magnet above or open a saved file from Library.",
                    FontSize = 11.5,
                    Foreground = (Brush)Application.Current.Resources["Sub"],
                    Margin = new Thickness(2, 4, 2, 4),
                    TextWrapping = TextWrapping.Wrap,
                });
                return;
            }

            foreach (var t in items)
            {
                var pct = t.Length > 0 ? Math.Min(100, t.BytesCompleted * 100.0 / t.Length) : 0;
                var box = new Border
                {
                    CornerRadius = new CornerRadius(10),
                    Background = new SolidColorBrush(Color.FromArgb(0xB8, 0xFF, 0xFF, 0xFF)),
                    BorderBrush = new SolidColorBrush(Color.FromArgb(0x14, 0x0F, 0x17, 0x2A)),
                    BorderThickness = new Thickness(1),
                    Padding = new Thickness(10, 8, 10, 8),
                    Margin = new Thickness(0, 0, 0, 6),
                };
                var sp = new StackPanel();
                sp.Children.Add(new TextBlock
                {
                    Text = t.Name,
                    FontWeight = FontWeights.Bold,
                    FontSize = 12,
                    TextTrimming = TextTrimming.CharacterEllipsis,
                });
                sp.Children.Add(new TextBlock
                {
                    Text = $"{pct:0.0}% · {ApiClient.FmtBytes(t.BytesCompleted)}/{ApiClient.FmtBytes(t.Length)} · {ApiClient.FmtSpeed(t.DlBps)} · {t.ActivePeers} peers · ETA {ApiClient.FmtEta(t.EtaSec)}",
                    FontFamily = (FontFamily)Application.Current.Resources["Mono"],
                    FontSize = 10,
                    Foreground = (Brush)Application.Current.Resources["Sub"],
                    Margin = new Thickness(0, 2, 0, 4),
                });
                var barWrap = new Border
                {
                    Height = 6,
                    CornerRadius = new CornerRadius(3),
                    Background = new SolidColorBrush(Color.FromArgb(0x14, 0x0F, 0x17, 0x2A)),
                    ClipToBounds = true,
                };
                var barGrid = new Grid();
                barGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(Math.Max(0.01, pct), GridUnitType.Star) });
                barGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(Math.Max(0.01, 100 - pct), GridUnitType.Star) });
                var barFill = new Border
                {
                    CornerRadius = new CornerRadius(3),
                    Background = (Brush)Application.Current.Resources["Ocean"],
                };
                barGrid.Children.Add(barFill);
                barWrap.Child = barGrid;
                sp.Children.Add(barWrap);

                var acts = new StackPanel { Orientation = Orientation.Horizontal, Margin = new Thickness(0, 6, 0, 0) };
                if (t.PrimaryVideoIdx >= 0)
                {
                    var playBtn = new Button { Style = (Style)Application.Current.Resources["PrimaryBtn"], Content = "PotPlayer", Padding = new Thickness(9, 3, 9, 3), FontSize = 11 };
                    var ih = t.InfoHash; var idx = t.PrimaryVideoIdx;
                    playBtn.Click += async (_, _) =>
                    {
                        var ok = await _api.PostJsonAsync("/api/play", new { infoHash = ih, fileIndex = idx });
                        Toast(ok ? "Launched in PotPlayer" : "Failed to launch PotPlayer");
                    };
                    acts.Children.Add(playBtn);
                }
                var pauseBtn = new Button { Style = (Style)Application.Current.Resources["SoftBtn"], Content = t.Paused ? "Resume" : "Pause", Padding = new Thickness(9, 3, 9, 3), FontSize = 11, Margin = new Thickness(6, 0, 0, 0) };
                var tIh = t.InfoHash; var nextPause = !t.Paused;
                pauseBtn.Click += async (_, _) =>
                {
                    await _api.PostJsonAsync("/api/pause", new { infoHash = tIh, paused = nextPause });
                    Toast(nextPause ? "Paused" : "Resumed");
                };
                acts.Children.Add(pauseBtn);

                var rmBtn = new Button { Style = (Style)Application.Current.Resources["DangerBtn"], Content = "Delete", Padding = new Thickness(9, 3, 9, 3), FontSize = 11, Margin = new Thickness(6, 0, 0, 0) };
                rmBtn.Click += async (_, _) =>
                {
                    if (MessageBox.Show($"Remove torrent and delete its files?\n\n{t.Name}", "DualTorrent", MessageBoxButton.YesNo, MessageBoxImage.Warning) != MessageBoxResult.Yes) return;
                    await _api.PostJsonAsync("/api/remove", new { infoHash = tIh, deleteFiles = true });
                    Toast("Deleted torrent & files");
                };
                acts.Children.Add(rmBtn);
                sp.Children.Add(acts);

                box.Child = sp;
                ActiveList.Children.Add(box);
            }
        }

        private void RenderLibrary(List<LibraryEntry> items)
        {
            var q = (LibSearch.Text ?? "").Trim().ToLowerInvariant();
            var onlyVideos = LibFilterVideos.IsChecked == true;
            var filtered = items
                .Where(i => (!onlyVideos || i.IsVideo) && (string.IsNullOrEmpty(q) || i.Name.ToLowerInvariant().Contains(q)))
                .OrderByDescending(i => i.IsVideo)
                .ThenByDescending(i => i.Size)
                .ToList();
            var sig = (onlyVideos ? "V:" : "A:") + q + "|" + string.Join("|", filtered.Select(i => $"{i.RelPath}:{i.Size}:{i.ProbeText}"));
            if (sig == _lastLibSig) return;
            _lastLibSig = sig;
            LibList.Children.Clear();

            if (filtered.Count == 0)
            {
                LibList.Children.Add(new TextBlock
                {
                    Text = items.Count == 0 ? "Library is empty — completed downloads appear here." : "No files match your filter.",
                    Foreground = (Brush)Application.Current.Resources["Sub"],
                    FontSize = 12,
                    Margin = new Thickness(6, 12, 6, 12),
                });
                return;
            }

            foreach (var it in filtered)
            {
                var card = new Border
                {
                    CornerRadius = new CornerRadius(11),
                    Background = new SolidColorBrush(Color.FromArgb(0xC8, 0xFF, 0xFF, 0xFF)),
                    BorderBrush = new SolidColorBrush(Color.FromArgb(0x14, 0x0F, 0x17, 0x2A)),
                    BorderThickness = new Thickness(1),
                    Padding = new Thickness(11, 9, 11, 9),
                    Margin = new Thickness(0, 0, 0, 7),
                };
                var sp = new StackPanel();
                sp.Children.Add(new TextBlock { Text = it.Name, FontWeight = FontWeights.Bold, FontSize = 12.2, TextWrapping = TextWrapping.Wrap });
                var meta = $"{ApiClient.FmtBytes(it.Size)} · {it.ModTime}";
                if (!string.IsNullOrEmpty(it.ProbeText)) meta += $" · {it.ProbeText}";
                sp.Children.Add(new TextBlock
                {
                    Text = meta,
                    FontFamily = (FontFamily)Application.Current.Resources["Mono"],
                    FontSize = 10.2,
                    Foreground = (Brush)Application.Current.Resources["Wifi"],
                    Margin = new Thickness(0, 2, 0, 6),
                });
                var acts = new StackPanel { Orientation = Orientation.Horizontal };
                if (it.IsVideo)
                {
                    var play = new Button { Style = (Style)Application.Current.Resources["PrimaryBtn"], Content = "Play in PotPlayer", Padding = new Thickness(10, 4, 10, 4), FontSize = 11.2 };
                    var rel = it.RelPath;
                    play.Click += async (_, _) =>
                    {
                        var ok = await _api.PostJsonAsync("/api/library/play", new { path = rel });
                        Toast(ok ? "Opened in PotPlayer" : "Play failed");
                    };
                    acts.Children.Add(play);
                }
                var rev = new Button { Style = (Style)Application.Current.Resources["SoftBtn"], Content = "Folder", Padding = new Thickness(9, 4, 9, 4), FontSize = 11.2, Margin = new Thickness(6, 0, 0, 0) };
                var rel2 = it.RelPath;
                rev.Click += async (_, _) => await _api.PostJsonAsync("/api/library/reveal", new { path = rel2 });
                acts.Children.Add(rev);

                var del = new Button { Style = (Style)Application.Current.Resources["DangerBtn"], Content = "Delete", Padding = new Thickness(9, 4, 9, 4), FontSize = 11.2, Margin = new Thickness(6, 0, 0, 0) };
                var name2 = it.Name; var sz2 = it.Size;
                del.Click += async (_, _) =>
                {
                    if (MessageBox.Show($"Permanently delete from disk?\n\n{name2} ({ApiClient.FmtBytes(sz2)})", "DualTorrent", MessageBoxButton.YesNo, MessageBoxImage.Warning) != MessageBoxResult.Yes) return;
                    var ok = await _api.PostJsonAsync("/api/library/delete", new { path = rel2 });
                    _lastLibSig = "";
                    Toast(ok ? $"Deleted · freed {ApiClient.FmtBytes(sz2)}" : "Delete failed");
                    await RefreshAsync();
                };
                acts.Children.Add(del);
                sp.Children.Add(acts);
                card.Child = sp;
                LibList.Children.Add(card);
            }
        }

        private void RenderLogs(List<LogRow> logs)
        {
            var sb = new StringBuilder();
            foreach (var e in logs)
                sb.AppendLine($"{e.Ts} [{e.Level,-5}] [{e.Cat,-9}] {e.Msg}");
            LogView.Text = sb.ToString();
            LogScroll.ScrollToEnd();
        }

        private void ApplyPageVisuals(string page)
        {
            ControlPage.Visibility = page == "control" ? Visibility.Visible : Visibility.Collapsed;
            LibraryPage.Visibility = page == "library" ? Visibility.Visible : Visibility.Collapsed;
            ActivityPage.Visibility = page == "activity" ? Visibility.Visible : Visibility.Collapsed;

            double targetX = page == "control" ? 0 : (page == "library" ? 62 : 124);
            if (_shotMode)
            {
                SegMove.X = targetX;
            }
            else
            {
                SegMove.BeginAnimation(TranslateTransform.XProperty, new DoubleAnimation(targetX, TimeSpan.FromMilliseconds(180))
                {
                    EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut },
                });
            }
        }

        private void Toast(string msg)
        {
            ToastText.Text = msg;
            ToastText.Visibility = Visibility.Visible;
            _toastTimer.Stop();
            _toastTimer.Start();
        }

        private static string FormatUptime(long s)
        {
            if (s < 60) return $"{s}s";
            var m = s / 60;
            if (m < 60) return $"{m}m {s % 60}s";
            return $"{m / 60}h {m % 60}m";
        }

        private void OnMagnetTextChanged(object sender, TextChangedEventArgs e)
        {
            MagnetHint.Visibility = string.IsNullOrEmpty(MagnetBox.Text) ? Visibility.Visible : Visibility.Collapsed;
        }

        private void OnLibFilterClick(object sender, RoutedEventArgs e)
        {
            _lastLibSig = "";
            RenderLibrary(_state.Library);
        }

        // UI Event Handlers
        private void OnDrag(object sender, MouseButtonEventArgs e)
        {
            if (e.LeftButton == MouseButtonState.Pressed) DragMove();
        }
        private void OnMinimize(object sender, RoutedEventArgs e) => Hide();
        private void OnClose(object sender, RoutedEventArgs e) => Hide();
        private void OnKeyDown(object sender, KeyEventArgs e)
        {
            if (e.Key == Key.Escape) Hide();
        }
        private void OnPageChanged(object sender, RoutedEventArgs e)
        {
            if (!IsLoaded) return;
            var page = SegLibrary.IsChecked == true ? "library" : (SegActivity.IsChecked == true ? "activity" : "control");
            _activePage = page;
            ApplyPageVisuals(page);
            if (page == "activity" && !_shotMode) _ = RefreshAsync();
        }
        private async void OnEngineToggle(object sender, RoutedEventArgs e)
        {
            if (_state.Online)
            {
                await _api.StopEngineAsync();
                Toast("Stopping engine…");
            }
            else
            {
                ApiClient.StartEngine();
                Toast("Starting DualTorrent v3 engine…");
            }
            await Task.Delay(700);
            await RefreshAsync();
        }
        private async void OnRestart(object sender, RoutedEventArgs e)
        {
            Toast("Restarting engine…");
            await _api.RestartEngineAsync();
            await RefreshAsync();
        }
        private async void OnModeClick(object sender, RoutedEventArgs e)
        {
            var mode = ModeWifi.IsChecked == true ? "wifi" : (ModeBb.IsChecked == true ? "pppoe" : "dual");
            await _api.PostJsonAsync("/api/mode", new { mode });
            Toast($"Bonding mode: {mode.ToUpperInvariant()}");
            await RefreshAsync();
        }
        private async void OnSeedBoost(object sender, RoutedEventArgs e)
        {
            var next = _state.UploadLimit == 0 ? 4 * 1024 * 1024 : 0;
            await _api.PostJsonAsync("/api/upload-limit", new { bytesPerSec = next });
            Toast(next == 0 ? "Seed Boost ON (Unlimited upload)" : "Upload capped at 4 MB/s");
            await RefreshAsync();
        }
        private void OnPasteMagnet(object sender, RoutedEventArgs e)
        {
            try
            {
                var t = Clipboard.GetText().Trim();
                if (!string.IsNullOrEmpty(t))
                {
                    MagnetBox.Text = t;
                    if (t.StartsWith("magnet:?", StringComparison.OrdinalIgnoreCase)) OnAddMagnet(sender, e);
                }
            }
            catch { }
        }
        private void OnMagnetKey(object sender, KeyEventArgs e)
        {
            if (e.Key == Key.Enter) OnAddMagnet(sender, e);
        }
        private async void OnAddMagnet(object sender, RoutedEventArgs e)
        {
            var mag = (MagnetBox.Text ?? "").Trim();
            if (string.IsNullOrEmpty(mag)) { Toast("Paste a magnet link first"); return; }
            if (!_state.Online) { ApiClient.StartEngine(); await Task.Delay(1200); }
            var ok = await _api.PostJsonAsync("/api/add", new { magnet = mag, autoPlay = false });
            if (ok) { MagnetBox.Text = ""; Toast("Added magnet — fetching metadata…"); await RefreshAsync(); }
            else Toast("Failed to add magnet");
        }
        private void OnOpenWebUi(object sender, RoutedEventArgs e) => ApiClient.OpenWebUi();
        private void OnOpenDownloads(object sender, RoutedEventArgs e) => ApiClient.OpenDownloads(_state.SaveDir);
        private void OnJumpLogs(object sender, RoutedEventArgs e) => ShowPage("activity");
        private void OnLibSearchChanged(object sender, TextChangedEventArgs e)
        {
            LibSearchHint.Visibility = string.IsNullOrEmpty(LibSearch.Text) ? Visibility.Visible : Visibility.Collapsed;
            _lastLibSig = "";
            RenderLibrary(_state.Library);
        }
        private async void OnLibClear(object sender, RoutedEventArgs e)
        {
            if (_state.Library.Count == 0) return;
            if (MessageBox.Show($"Permanently delete ALL {_state.Library.Count} files ({ApiClient.FmtBytes(_state.LibrarySize)})?", "DualTorrent", MessageBoxButton.YesNo, MessageBoxImage.Warning) != MessageBoxResult.Yes) return;
            await _api.PostJsonAsync("/api/library/clear", new { });
            _lastLibSig = "";
            Toast("Library cleared");
            await RefreshAsync();
        }
        private void OnCopyLogs(object sender, RoutedEventArgs e)
        {
            try { Clipboard.SetText(LogView.Text); Toast("Logs copied"); } catch { }
        }
        private async void OnClearLogs(object sender, RoutedEventArgs e)
        {
            await _api.PostJsonAsync("/api/logs/clear", new { });
            LogView.Text = "";
            Toast("Logs cleared");
        }
    }
}
