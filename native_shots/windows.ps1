# Opens the Windows dropdown of the real tool on a pretend Core, and picks from it.
param([string]$Program)
$Out = "native_shots\shots"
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
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
  [DllImport("user32.dll")] static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
  public static string Front() { var s = new StringBuilder(128); GetWindowText(GetForegroundWindow(), s, 128); return s.ToString(); }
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

function Screen([string]$title) {
    $b = [Windows.Forms.Screen]::PrimaryScreen.Bounds
    $i = New-Object Drawing.Bitmap $b.Width, $b.Height
    ([Drawing.Graphics]::FromImage($i)).CopyFromScreen(0, 0, 0, 0, $i.Size); $i.Save("$((Resolve-Path $Out).Path)\$title.png")
}
Get-Process CloudExperienceHost*, WWAHost*, UserOOBEBroker*, WebExperienceHost* -ErrorAction SilentlyContinue | Stop-Process -Force
if (-not (Get-Process explorer -ErrorAction SilentlyContinue)) { Start-Process explorer.exe; Start-Sleep 8 }
Add-Type -OutputAssembly "$PWD\fake.exe" -OutputType ConsoleApplication -ReferencedAssemblies System.ServiceProcess @"
public class Fake : System.ServiceProcess.ServiceBase { public static void Main() { Run(new Fake()); } }
"@
sc.exe create SynnaxCore binPath= "$PWD\fake.exe" start= auto; sc.exe start SynnaxCore; Start-Sleep 2
$core = (Get-CimInstance Win32_Service -Filter "Name='SynnaxCore'").ProcessId; "the pretend Core is process $core"
$now = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()
function Ago([int]$m) { "$($now - $m * 60000)000000" }
New-Item -ItemType Directory -Force pretend | Out-Null
$state = @{ version = "0.63.0"; data = "C:\ProgramData\Synnax\data"; phase = "running"; step = "serve"; process = $core; started = (Ago 1620); updated = (Ago 0)
  addresses = @(@{ host = "localhost"; network_host = "test-cell-2"; port = 9090; secure = $true; loopback = $false; plain_loopback = $true })
  activities = @(@{ type = "task"; name = "Tank pressures"; started = (Ago 102); auto_start = $true }, @{ type = "task"; name = "Load cells"; started = (Ago 102); auto_start = $false }, @{ type = "writer"; name = "Valve control"; started = (Ago 12) }) }
[IO.File]::WriteAllText("$PWD\pretend\core.json", ($state | ConvertTo-Json -Depth 5))
$env:SYNNAX_MANAGER_STATE = "$PWD\pretend"
$p = Start-Process $Program --background -PassThru -RedirectStandardError "$Out\windows.txt"; Start-Sleep 12
$icon = [L]::Of($p.Id, $false, "tray_icon_app") | Select-Object -First 1
function Toggle { [void][L]::PostMessage($icon, 6002, [IntPtr]::Zero, [IntPtr]0x202); Start-Sleep 2 }
function Keys([string]$k) { [Windows.Forms.SendKeys]::SendWait($k); Start-Sleep -Milliseconds 400 }
function Windows([string]$when) { foreach ($h in [L]::Of($p.Id, $true, "")) { $r = New-Object R; [void][L]::GetWindowRect($h, [ref]$r); "$when`: a window of $($r.Rt - $r.L) x $($r.B - $r.T) at $($r.L), $($r.T)" } }
Toggle; Windows "panel"; Screen "real-win-panel"
Keys "{DOWN}"; Keys "{DOWN}"; Keys "{ENTER}"; Start-Sleep 2; Windows "restart"; Screen "real-win-restart"
Keys "{ESC}"; Start-Sleep 1; Windows "after escape"
Toggle; Keys "{DOWN}"; Keys "{DOWN}"; Keys "{DOWN}"; Keys "{ENTER}"; Start-Sleep 3; Windows "stop"; Screen "real-win-stop"
Keys "{ENTER}"; Start-Sleep 1; Toggle; Windows "after the failure"; Screen "real-win-after"
Keys "{ESC}"
# A failure while the window is in front, and one while it is behind another program.
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
function Press([string]$name) {
    $root = [Windows.Automation.AutomationElement]::RootElement
    $byProcess = New-Object Windows.Automation.PropertyCondition([Windows.Automation.AutomationElement]::ProcessIdProperty, $p.Id)
    $byName = New-Object Windows.Automation.PropertyCondition([Windows.Automation.AutomationElement]::NameProperty, $name)
    for ($i = 0; $i -lt 8; $i++) {
        foreach ($w in $root.FindAll("Children", $byProcess)) {
            $b = $w.FindFirst("Descendants", $byName)
            if ($b) { $b.GetCurrentPattern([Windows.Automation.InvokePattern]::Pattern).Invoke(); "pressed $name"; return }
        }
        Start-Sleep 1
    }
    "no button $name"
}
$state.activities = @(); [IO.File]::WriteAllText("$PWD\pretend\core.json", ($state | ConvertTo-Json -Depth 5)); Start-Sleep 3
Start-Process $Program; Start-Sleep 6; "in front: $([L]::Front())"
Press "Stop"; Start-Sleep 3; Windows "failed in front"; "in front: $([L]::Front())"; Screen "real-win-fail-in-front"
Start-Process notepad.exe; Start-Sleep 4; "in front: $([L]::Front())"
Toggle; Keys "{DOWN}"; Keys "{DOWN}"; Keys "{DOWN}"; Keys "{ENTER}"; Start-Sleep 3; Windows "failed behind"; "in front: $([L]::Front())"; Screen "real-win-fail-behind"
Get-Content "$Out\windows.txt"; if ($p.HasExited) { "the tool ended"; exit 1 }
