# Photographs the window and the panel of the tool in both themes.
param([string]$Program, [string]$Name, [string]$Out = "photos")
Add-Type -AssemblyName System.Drawing, System.Windows.Forms
Add-Type @"
using System; using System.Collections.Generic; using System.Runtime.InteropServices; using System.Text;
public struct R { public int L, T, Rt, B; }
public class L {
  delegate bool F(IntPtr h, IntPtr l);
  [DllImport("user32.dll")] static extern bool EnumWindows(F f, IntPtr l);
  [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
  [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr h, out uint p);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetClassName(IntPtr h, StringBuilder s, int n);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out R r);
  [DllImport("user32.dll")] public static extern bool GetClientRect(IntPtr h, out R r);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
  [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern IntPtr SendMessageTimeout(IntPtr h, uint m, IntPtr w, string l, uint f, uint t, out IntPtr r);
  static bool Wide(IntPtr h) { R r; GetWindowRect(h, out r); return r.Rt - r.L > 100; }
  public static List<IntPtr> Of(uint id, bool visible, string cls) { var found = new List<IntPtr>();
    EnumWindows((h, l) => { uint p; GetWindowThreadProcessId(h, out p); var s = new StringBuilder(128); GetClassName(h, s, 128);
      if (p == id && (!visible || (IsWindowVisible(h) && Wide(h))) && (String.IsNullOrEmpty(cls) || s.ToString() == cls)) found.Add(h); return true; }, IntPtr.Zero); return found; }
}
"@
[void][L]::SetProcessDPIAware()
New-Item -ItemType Directory -Force $Out | Out-Null
"Windows $([Environment]::OSVersion.Version), screen $([Windows.Forms.Screen]::PrimaryScreen.Bounds)"
function Photo([string]$title, $h, [int]$zoom = 1, [int]$corner = 0) {
    $r = New-Object R; [void][L]::GetWindowRect($h, [ref]$r)
    $x = $r.L - 14; $y = $r.T - 14; $w = $r.Rt - $r.L + 28; $t = $r.B - $r.T + 28
    if ($corner) { $x = $r.L - 6; $y = $r.T - 6; $w = $corner; $t = $corner }
    $i = New-Object Drawing.Bitmap $w, $t
    ([Drawing.Graphics]::FromImage($i)).CopyFromScreen($x, $y, 0, 0, $i.Size)
    $b = New-Object Drawing.Bitmap ($w * $zoom), ($t * $zoom)
    $g = [Drawing.Graphics]::FromImage($b); $g.InterpolationMode = "NearestNeighbor"; $g.PixelOffsetMode = "Half"
    $g.DrawImage($i, 0, 0, $w * $zoom, $t * $zoom)
    $b.Save("$((Resolve-Path $Out).Path)\$Name $title.png")
}
$themes = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize"
$tool = "$env:ProgramFiles\Synnax\Core\Manager\synnax-manager.exe"
Get-Process synnax-manager -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep 1
Copy-Item $Program $tool -Force
foreach ($theme in "dark", "light") {
    $light = [int]($theme -eq "light")
    New-Item $themes -Force | Out-Null
    Set-ItemProperty $themes AppsUseLightTheme $light -Type DWord; Set-ItemProperty $themes SystemUsesLightTheme $light -Type DWord
    $answer = [IntPtr]::Zero
    [void][L]::SendMessageTimeout([IntPtr]0xffff, 0x1A, [IntPtr]::Zero, "ImmersiveColorSet", 2, 2000, [ref]$answer)
    $p = Get-Process synnax-manager -ErrorAction SilentlyContinue
    if (-not $p) { $p = Start-Process $tool -PassThru -RedirectStandardError "$Out\$Name $theme.txt"; Start-Sleep 12 } else { Start-Sleep 4 }
    # The second theme changes under the open window.
    $shown = [L]::Of($p.Id, $true, "")
    if (-not $shown) { "no window in $theme" }
    foreach ($h in $shown) {
        $r = New-Object R; [void][L]::GetWindowRect($h, [ref]$r); $c = New-Object R; [void][L]::GetClientRect($h, [ref]$c)
        "$theme window: outer $($r.Rt - $r.L) x $($r.B - $r.T), page $($c.Rt) x $($c.B)"
        Photo "$theme window" $h; Photo "$theme window corner" $h 8 60
    }
}
foreach ($h in [L]::Of($p.Id, $true, "")) { [void][L]::PostMessage($h, 0x10, [IntPtr]::Zero, [IntPtr]::Zero) }
Start-Sleep 2
foreach ($theme in "light", "dark") {
    $light = [int]($theme -eq "light")
    Set-ItemProperty $themes AppsUseLightTheme $light -Type DWord; Set-ItemProperty $themes SystemUsesLightTheme $light -Type DWord
    [void][L]::SendMessageTimeout([IntPtr]0xffff, 0x1A, [IntPtr]::Zero, "ImmersiveColorSet", 2, 2000, [ref]$answer)
    Start-Sleep 3
    $icon = [L]::Of($p.Id, $false, "tray_icon_app") | Select-Object -First 1
    "icon window $icon"
    [void][L]::PostMessage($icon, 6002, [IntPtr]::Zero, [IntPtr]0x202); Start-Sleep 4
    $open = [L]::Of($p.Id, $true, "")
    if (-not $open) { "no panel in $theme" }
    foreach ($h in $open) {
        $r = New-Object R; [void][L]::GetWindowRect($h, [ref]$r)
        "$theme panel: $($r.Rt - $r.L) x $($r.B - $r.T) at $($r.L), $($r.T)"
        Photo "$theme panel" $h; Photo "$theme panel corner" $h 8 60
    }
    [void][L]::PostMessage($icon, 6002, [IntPtr]::Zero, [IntPtr]0x202); Start-Sleep 2
}
