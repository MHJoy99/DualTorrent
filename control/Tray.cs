using System;
using System.Drawing;
using System.IO;
using System.Windows.Forms;

namespace DualTorrentControl
{
    public sealed class TrayHost : IDisposable
    {
        private readonly ApiClient _api;
        private readonly PanelWindow _panel;
        private readonly Action<bool> _exit;
        private readonly NotifyIcon _icon;
        private readonly ToolStripMenuItem _statusItem;
        private readonly ToolStripMenuItem _modeDual;
        private readonly ToolStripMenuItem _modeWifi;
        private readonly ToolStripMenuItem _modeBb;
        private readonly ToolStripMenuItem _seedBoostItem;
        private readonly ToolStripMenuItem _startStopItem;
        private EngineState _last = new();
        private bool _disposed;

        public TrayHost(ApiClient api, PanelWindow panel, Action<bool> exit)
        {
            _api = api;
            _panel = panel;
            _exit = exit;

            var menu = new ContextMenuStrip();
            _statusItem = new ToolStripMenuItem("DualTorrent — Checking…") { Enabled = false };
            menu.Items.Add(_statusItem);
            menu.Items.Add(new ToolStripSeparator());

            menu.Items.Add("Open Control Panel", null, (_, _) => _panel.ShowPage("control"));
            menu.Items.Add("Downloaded Library…", null, (_, _) => _panel.ShowPage("library"));
            menu.Items.Add("Activity & Dev Logs…", null, (_, _) => _panel.ShowPage("activity"));
            menu.Items.Add("Open Full Web UI (Browser)", null, (_, _) => ApiClient.OpenWebUi());
            menu.Items.Add("Open Downloads Folder", null, (_, _) => ApiClient.OpenDownloads(_last.SaveDir));
            menu.Items.Add(new ToolStripSeparator());

            var modeMenu = new ToolStripMenuItem("Bonding Mode");
            _modeDual = new ToolStripMenuItem("Dual 50/50", null, async (_, _) => await _api.PostJsonAsync("/api/mode", new { mode = "dual" }));
            _modeWifi = new ToolStripMenuItem("Wi-Fi Only", null, async (_, _) => await _api.PostJsonAsync("/api/mode", new { mode = "wifi" }));
            _modeBb = new ToolStripMenuItem("Broadband Only", null, async (_, _) => await _api.PostJsonAsync("/api/mode", new { mode = "pppoe" }));
            modeMenu.DropDownItems.AddRange(new ToolStripItem[] { _modeDual, _modeWifi, _modeBb });
            menu.Items.Add(modeMenu);

            _seedBoostItem = new ToolStripMenuItem("Seed Boost (Unlimited Upload)", null, async (_, _) =>
            {
                var next = _last.UploadLimit == 0 ? 4 * 1024 * 1024 : 0;
                await _api.PostJsonAsync("/api/upload-limit", new { bytesPerSec = next });
            });
            menu.Items.Add(_seedBoostItem);
            menu.Items.Add(new ToolStripSeparator());

            _startStopItem = new ToolStripMenuItem("Start Engine", null, async (_, _) =>
            {
                if (_last.Online) await _api.StopEngineAsync();
                else ApiClient.StartEngine();
            });
            menu.Items.Add(_startStopItem);
            menu.Items.Add("Restart Engine", null, async (_, _) => await _api.RestartEngineAsync());
            menu.Items.Add(new ToolStripSeparator());
            menu.Items.Add("Exit Panel (Keep Engine)", null, (_, _) => _exit(false));
            menu.Items.Add("Quit Everything (Stop Engine)", null, (_, _) => _exit(true));

            Icon ico;
            if (File.Exists(ApiClient.IconPath))
            {
                ico = new Icon(ApiClient.IconPath);
            }
            else
            {
                ico = SystemIcons.Application;
            }

            _icon = new NotifyIcon
            {
                Icon = ico,
                Text = "DualTorrent Control Panel",
                ContextMenuStrip = menu,
                Visible = true,
            };
            _icon.MouseClick += (_, e) =>
            {
                if (e.Button == MouseButtons.Left)
                    _panel.ToggleVisibility();
            };
            _panel.StateUpdated += OnState;
        }

        private void OnState(EngineState st)
        {
            if (_disposed) return;
            _last = st;
            try
            {
                if (st.Online)
                {
                    var total = Math.Max(st.Wifi.RxBps + st.Broadband.RxBps, st.TotalTorrentBps);
                    var tip = $"DualTorrent • {ApiClient.FmtSpeed(total)} ({ApiClient.FmtMbps(total)})\n" +
                              $"Wi-Fi {ApiClient.FmtSpeed(st.Wifi.RxBps)} | BB {ApiClient.FmtSpeed(st.Broadband.RxBps)}";
                    _icon.Text = tip.Length > 63 ? tip[..63] : tip;
                    _statusItem.Text = $"● Live — {ApiClient.FmtSpeed(total)} · {st.Torrents.Count} active";
                    _startStopItem.Text = "Stop Engine";
                    _modeDual.Checked = st.Mode == "dual";
                    _modeWifi.Checked = st.Mode == "wifi";
                    _modeBb.Checked = st.Mode == "pppoe";
                    _seedBoostItem.Checked = st.UploadLimit == 0;
                }
                else
                {
                    _icon.Text = "DualTorrent • Engine Stopped";
                    _statusItem.Text = "○ Engine Stopped";
                    _startStopItem.Text = "Start Engine";
                    _modeDual.Checked = _modeWifi.Checked = _modeBb.Checked = false;
                    _seedBoostItem.Checked = false;
                }
            }
            catch { }
        }

        public void Dispose()
        {
            if (_disposed) return;
            _disposed = true;
            _panel.StateUpdated -= OnState;
            _icon.Visible = false;
            _icon.Dispose();
        }
    }
}
