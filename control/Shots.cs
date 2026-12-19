using System;
using System.IO;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Media;
using System.Windows.Media.Imaging;

namespace DualTorrentControl
{
    public static class Shots
    {
        public static async Task RenderAllAsync(ApiClient api, string outDir)
        {
            Directory.CreateDirectory(outDir);
            var st = await api.GetStateAsync();
            var logs = await api.GetLogsAsync(120);

            var win = new PanelWindow(api, shotMode: true);
            win.Left = -3200;
            win.Top = -3200;
            win.ShowActivated = false;
            win.Show();
            win.ApplyStateForShot(st, logs);

            await SavePageAsync(win, "control", Path.Combine(outDir, "panel-control.png"));
            await SavePageAsync(win, "library", Path.Combine(outDir, "panel-library.png"));
            await SavePageAsync(win, "activity", Path.Combine(outDir, "panel-activity.png"));

            win.ForceClose();
        }

        private static async Task SavePageAsync(PanelWindow win, string page, string file)
        {
            win.ShowPage(page);
            await Task.Delay(260);
            win.UpdateLayout();
            var dpi = VisualTreeHelper.GetDpi(win);
            var target = (FrameworkElement)win.Content;
            target.Width = win.Width;
            target.Measure(new Size(win.Width, double.PositiveInfinity));
            target.Arrange(new Rect(0, 0, win.Width, target.DesiredSize.Height));
            target.UpdateLayout();
            var w = Math.Max(1, (int)Math.Ceiling(win.Width * dpi.DpiScaleX));
            var h = Math.Max(1, (int)Math.Ceiling(target.DesiredSize.Height * dpi.DpiScaleY));
            var rtb = new RenderTargetBitmap(w, h, dpi.PixelsPerInchX, dpi.PixelsPerInchY, PixelFormats.Pbgra32);
            var dv = new DrawingVisual();
            using (var dc = dv.RenderOpen())
            {
                var vb = new VisualBrush(target) { Stretch = Stretch.None, AlignmentX = AlignmentX.Left, AlignmentY = AlignmentY.Top };
                dc.DrawRectangle(vb, null, new Rect(0, 0, win.Width, target.DesiredSize.Height));
            }
            rtb.Render(dv);
            var enc = new PngBitmapEncoder();
            enc.Frames.Add(BitmapFrame.Create(rtb));
            using var fs = File.Create(file);
            enc.Save(fs);
        }
    }
}
