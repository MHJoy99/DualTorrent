using System;
using System.IO;
using System.IO.Pipes;
using System.Linq;
using System.Threading;
using System.Threading.Tasks;
using System.Windows;

namespace DualTorrentControl
{
    public partial class App : Application
    {
        private const string MutexName = @"Local\DualTorrentControl.SingleInstance";
        private const string PipeName = "DualTorrentControl.Pipe";

        private Mutex? _mutex;
        private TrayHost? _tray;
        private PanelWindow? _panel;
        private readonly ApiClient _api = new();
        private readonly CancellationTokenSource _cts = new();

        protected override async void OnStartup(StartupEventArgs e)
        {
            base.OnStartup(e);

            // Offscreen screenshot mode for visual verification without hijacking screen
            var shotIdx = Array.FindIndex(e.Args, a => a.Equals("--shot", StringComparison.OrdinalIgnoreCase));
            if (shotIdx >= 0 && shotIdx + 1 < e.Args.Length)
            {
                var outDir = e.Args[shotIdx + 1];
                try
                {
                    await Shots.RenderAllAsync(_api, outDir);
                    Shutdown(0);
                }
                catch (Exception ex)
                {
                    File.WriteAllText(Path.Combine(outDir, "shot_error.txt"), ex.ToString());
                    Shutdown(1);
                }
                return;
            }

            var wantLogs = e.Args.Any(a => a.Equals("--logs", StringComparison.OrdinalIgnoreCase));
            var wantLib = e.Args.Any(a => a.Equals("--library", StringComparison.OrdinalIgnoreCase));
            var startMinimized = e.Args.Any(a => a.Equals("--tray", StringComparison.OrdinalIgnoreCase));

            _mutex = new Mutex(true, MutexName, out var created);
            if (!created)
            {
                SendIpc(wantLogs ? "LOGS" : wantLib ? "LIB" : "SHOW");
                Shutdown(0);
                return;
            }

            _panel = new PanelWindow(_api);
            _tray = new TrayHost(_api, _panel, ExitApp);

            // Auto-start engine if offline so launching Control Panel always makes DualTorrent ready
            var initial = await _api.GetStateAsync();
            if (!initial.Online)
            {
                ApiClient.StartEngine();
            }

            _ = Task.Run(() => ListenIpc(_cts.Token));

            if (wantLogs) _panel.ShowPage("activity");
            else if (wantLib) _panel.ShowPage("library");
            else if (!startMinimized) _panel.ShowPage("control");
        }

        private void ListenIpc(CancellationToken ct)
        {
            while (!ct.IsCancellationRequested)
            {
                try
                {
                    using var srv = new NamedPipeServerStream(PipeName, PipeDirection.In, 1, PipeTransmissionMode.Byte, PipeOptions.Asynchronous);
                    var task = srv.WaitForConnectionAsync(ct);
                    task.GetAwaiter().GetResult();
                    using var sr = new StreamReader(srv);
                    var cmd = (sr.ReadLine() ?? "SHOW").Trim().ToUpperInvariant();
                    Dispatcher.BeginInvoke(() =>
                    {
                        if (_panel == null) return;
                        if (cmd == "LOGS") _panel.ShowPage("activity");
                        else if (cmd == "LIB") _panel.ShowPage("library");
                        else _panel.ShowPage("control");
                    });
                }
                catch (OperationCanceledException) { break; }
                catch { Thread.Sleep(200); }
            }
        }

        private static void SendIpc(string msg)
        {
            try
            {
                using var cli = new NamedPipeClientStream(".", PipeName, PipeDirection.Out);
                cli.Connect(800);
                using var sw = new StreamWriter(cli) { AutoFlush = true };
                sw.WriteLine(msg);
            }
            catch { }
        }

        private async void ExitApp(bool stopEngine)
        {
            _cts.Cancel();
            if (stopEngine)
            {
                try { await _api.StopEngineAsync(); } catch { }
            }
            _tray?.Dispose();
            _panel?.ForceClose();
            _mutex?.Dispose();
            Shutdown(0);
        }

        protected override void OnExit(ExitEventArgs e)
        {
            _cts.Cancel();
            _tray?.Dispose();
            base.OnExit(e);
        }
    }
}
