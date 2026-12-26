# Opens, closes, and replaces the tool many times, and reports each time it froze or went away.
param([string]$Program, [int]$Case, [int]$Times = 20)
Add-Type @"
using System; using System.Collections.Generic; using System.Runtime.InteropServices; using System.Text;
public class W {
  delegate bool F(IntPtr h, IntPtr l);
  [DllImport("user32.dll")] static extern bool EnumWindows(F f, IntPtr l);
  [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
  [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr h, out uint p);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
  [DllImport("user32.dll")] static extern IntPtr SendMessageTimeout(IntPtr h, uint m, IntPtr w, IntPtr l, uint f, uint t, out IntPtr r);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
  public static List<long[]> Of(string name) {
    var ids = new HashSet<uint>(); foreach (var p in System.Diagnostics.Process.GetProcessesByName(name)) ids.Add((uint)p.Id);
    var found = new List<long[]>();
    EnumWindows((h, l) => { uint p; GetWindowThreadProcessId(h, out p); var s = new StringBuilder(64); GetWindowText(h, s, 64);
      if (ids.Contains(p) && IsWindowVisible(h) && s.ToString() == "Synnax Core") found.Add(new long[] { h.ToInt64(), p }); return true; }, IntPtr.Zero);
    return found; }
  [DllImport("ntdll.dll")] public static extern int NtSuspendProcess(IntPtr p);
  [DllImport("ntdll.dll")] public static extern int NtResumeProcess(IntPtr p);
  public static bool Answers(long h) { IntPtr r; return SendMessageTimeout(new IntPtr(h), 0, IntPtr.Zero, IntPtr.Zero, 2, 1000, out r) != IntPtr.Zero; }
}
"@
$dir = "C:\hang"; $exe = "$dir\synnax-manager.exe"; $n = 0
function Procs { @(Get-Process synnax-manager -ErrorAction SilentlyContinue) }
function Reset([string[]]$arguments) {
    Procs | Stop-Process -Force; Start-Sleep 1
    New-Item -ItemType Directory -Force $dir | Out-Null
    Copy-Item $Program $exe -Force; Set-Content "$dir\version" "0.0.0" -NoNewline
    if ($arguments) { Start-Process $exe $arguments } else { Start-Process $exe }
    Start-Sleep 5
}
function Replace-Tool { $script:n++; Set-Content "$dir\version" "0.0.$script:n" -NoNewline }
# Watches for some seconds, and says what was wrong at the end and on the way.
function Watch-Tool([int]$seconds, [bool]$window) {
    $frozen = 0; $most = 0; $end = (Get-Date).AddSeconds($seconds)
    while ((Get-Date) -lt $end) {
        $w = [W]::Of("synnax-manager"); $most = [Math]::Max($most, $w.Count)
        foreach ($one in $w) { if (-not [W]::Answers($one[0])) { $frozen++ } }
        Start-Sleep -Milliseconds 100
    }
    $p = (Procs).Count; $w = [W]::Of("synnax-manager")
    $bad = @()
    if ($p -ne 1) { $bad += "$p processes at the end" }
    if ($window -and $w.Count -ne 1) { $bad += "$($w.Count) windows at the end" }
    if ($frozen) { $bad += "frozen for about $frozen s" }
    if ($most -gt 1) { $bad += "$most windows at once" }
    $bad -join ", "
}
function Try-It([string]$title, [string[]]$arguments, [scriptblock]$act, [int]$seconds, [bool]$window) {
    $failed = 0; Reset $arguments
    foreach ($i in 1..$Times) {
        & $act
        $bad = Watch-Tool $seconds $window
        if ($bad) { $failed++; "  $title, $i`: $bad"; if ((Procs).Count -ne 1 -or $bad -match "frozen|0 windows") { Reset $arguments } }
    }
    "RESULT $title`: $failed of $Times went wrong"
}
$close = {
    foreach ($one in [W]::Of("synnax-manager")) { [void][W]::PostMessage([IntPtr]$one[0], 0x10, [IntPtr]::Zero, [IntPtr]::Zero) }
    Start-Sleep 1
}
# Replaces the tool, and stops the old copy for a moment once the new one starts, as on
# a computer where the old copy ends slowly.
$slow = {
    $old = (Procs)[0]; $null = $old.Handle; Replace-Tool
    $end = (Get-Date).AddSeconds(5)
    while ((Procs).Count -lt 2 -and (Get-Date) -lt $end) { }
    [void][W]::NtSuspendProcess($old.Handle); Start-Sleep -Milliseconds 700; [void][W]::NtResumeProcess($old.Handle)
}
switch ($Case) {
    1 { Try-It "replaced with its window open, slow end" @() $slow 8 $true }
    2 { Try-It "replaced with no window, slow end" @("--background") $slow 8 $false }
    3 {
        Try-It "started twice" @("--background") {
            Procs | Stop-Process -Force; Start-Sleep 1
            Start-Process $exe; Start-Sleep -Milliseconds (Get-Random -Maximum 1200); Start-Process $exe
        } 6 $true
    }
    4 {
        Try-It "replaced as the installer opens it" @("--background") {
            & $close; Replace-Tool; Start-Sleep -Milliseconds (Get-Random -Maximum 1500); Start-Process $exe
        } 7 $true
    }
    5 {
        Try-It "started many times at once" @("--background") {
            Procs | Stop-Process -Force; Start-Sleep 1
            foreach ($k in 1..8) { Start-Process $exe; Start-Sleep -Milliseconds 120 }
        } 14 $true
    }
}
Get-WinEvent -FilterHashtable @{ LogName = "Application"; StartTime = (Get-Date).AddMinutes(-20) } -ErrorAction SilentlyContinue |
    Where-Object { $_.Message -match "synnax-manager" } | Select-Object -First 6 | ForEach-Object { "EVENT $($_.TimeCreated) $($_.ProviderName) $(($_.Message -split "`n")[0..2] -join ' ')" }
Procs | Stop-Process -Force
