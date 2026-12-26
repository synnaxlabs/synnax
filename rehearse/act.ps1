# Stands for the person in a rehearsal: clicks in the real windows and photographs them.
Add-Type -AssemblyName System.Drawing, System.Windows.Forms, UIAutomationClient, UIAutomationTypes
$A = [Windows.Automation.AutomationElement]
Add-Type @"
using System; using System.Runtime.InteropServices;
public class Native { [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l); }
"@
$script:photo = 0
function Photo([string]$title) {
    $script:photo++
    $b = [Windows.Forms.Screen]::PrimaryScreen.Bounds
    $i = New-Object Drawing.Bitmap $b.Width, $b.Height
    ([Drawing.Graphics]::FromImage($i)).CopyFromScreen(0, 0, 0, 0, $i.Size)
    $i.Save((Join-Path $env:PHOTOS ("{0:d2} {1}.png" -f $script:photo, $title)))
}
function Window([string]$title) {
    $end = (Get-Date).AddSeconds(40)
    while ((Get-Date) -lt $end) {
        $w = $A::RootElement.FindAll("Children", [Windows.Automation.Condition]::TrueCondition) |
            Where-Object { $_.Current.Name -like $title } | Select-Object -First 1
        if ($w) { return $w }
        Start-Sleep 1
    }
    Write-Host "  no window $title"
}
function Find($window, [string]$label, [int]$seconds = 20) {
    $end = (Get-Date).AddSeconds($seconds)
    while ($window -and (Get-Date) -lt $end) {
        $e = $window.FindAll("Descendants", [Windows.Automation.Condition]::TrueCondition) |
            Where-Object { $_.Current.Name -like $label -and $_.Current.IsEnabled } | Select-Object -Last 1
        if ($e) { return $e }
        Start-Sleep 1
    }
}
function Press($window, [string]$label, [int]$seconds = 20) {
    $e = Find $window $label $seconds
    if (-not $e) { Write-Host "  no '$label'"; return $false }
    $p = $null
    foreach ($kind in [Windows.Automation.InvokePattern]::Pattern, [Windows.Automation.TogglePattern]::Pattern,
        [Windows.Automation.ExpandCollapsePattern]::Pattern) {
        if ($e.TryGetCurrentPattern($kind, [ref]$p)) {
            if ($p -is [Windows.Automation.InvokePattern]) { $p.Invoke() }
            elseif ($p -is [Windows.Automation.TogglePattern]) { $p.Toggle() } else { $p.Expand() }
            Write-Host "  pressed '$($e.Current.Name)'"; Start-Sleep 2; return $true
        }
    }
    if ($e.Current.NativeWindowHandle) {
        # BM_CLICK, for the buttons of an installer.
        [void][Native]::PostMessage([IntPtr]$e.Current.NativeWindowHandle, 0x00F5, [IntPtr]::Zero, [IntPtr]::Zero)
        Write-Host "  clicked '$($e.Current.Name)'"; Start-Sleep 2; return $true
    }
    Write-Host "  '$label' has no press"; return $false
}
function Names($window) {
    if (-not $window) { return }
    $n = $window.FindAll("Descendants", [Windows.Automation.Condition]::TrueCondition) |
        ForEach-Object { "$($_.Current.ControlType.ProgrammaticName -replace 'ControlType.','') '$($_.Current.Name)'" } |
        Where-Object { $_ -notmatch "''$" } | Select-Object -Unique
    Write-Host "  sees: $($n -join ' | ')"
}
function Installer([string]$path) {
    Start-Process $path; Start-Sleep 4
    $w = Window "Synnax Setup*"; Photo "installer first page"
    $null = Press $w "Next >"; Photo "installer options"
    $null = Press $w "Install"
}
function Type-In([string]$text) {
    [Windows.Forms.SendKeys]::SendWait($text); Start-Sleep 1
}
function Core([string[]]$arguments) { Write-Host "  command: $arguments"; $null = Run $synnax $arguments }
# Tries the window first, and the matching command when the window has no such button.
function Do-It([string[]]$labels, [string[]]$command) {
    $w = Window "Synnax Core"
    foreach ($label in $labels) { if (-not (Press $w $label)) { Names $w; if ($command) { Core $command }; return } }
}
function Act([string]$title) {
    Write-Host "ACT $title"
    switch ($title) {
        "the pages of the installer" { Installer $old; $w = Window "Synnax Setup*"; $null = Find $w "Finish" 120 }
        "the last page of the installer" { Names (Window "Synnax Setup*") }
        "the installer opens the tool" { $null = Press (Window "Synnax Setup*") "Finish"; Start-Sleep 12; Names (Window "Synnax Core") }
        "the window offers another port" {
            $w = Window "Synnax Core"
            if (Press $w "Use another port") {
                Photo "port question"; Names $w
                Type-In "^a"; Type-In "9099"; Photo "port typed"
                Type-In "{ENTER}"; Start-Sleep 25
            }
            if (Test-Refused) { Core "service", "set", "port", "9099" }
            Start-Sleep 5; Names (Window "Synnax Core")
        }
        "the setup opens the Console" {
            $chosen = [guid]::NewGuid().ToString("N")
            $ErrorActionPreference = "Continue"
            $chosen | & $synnax service setup 2>&1 | Out-Host
            Start-Sleep 5; Names (Window "Synnax Core")
        }
        "the icon shows the Core" { }
        "the Start menu opens the window" { Start-Process $startMenu; Start-Sleep 5; Names (Window "Synnax Core") }
        "a stop asks first" { Do-It "Stop"; Photo "stop question"; Names (Window "Synnax Core"); $null = Press (Window "Synnax Core") "Cancel" }
        "an administrator stops the Core" { Do-It "Stop", "Stop*"; Start-Sleep 12; if (-not (Test-Refused)) { Core "service", "stop", "--hold" }; Names (Window "Synnax Core") }
        "the Core starts again" { Do-It "Start Core"; Start-Sleep 12; if (Test-Refused) { Core "service", "start" }; Names (Window "Synnax Core") }
        "the switch lets other computers connect" {
            Do-It "Let other computers connect"; Photo "switch question"; Names (Window "Synnax Core")
            Core "service", "set", "other-computers", "on"; Start-Sleep 5; Names (Window "Synnax Core")
        }
        "the switch goes off again" { Core "service", "set", "other-computers", "off" }
        "the installer updates the Core" {
            Installer $new; $w = Window "Synnax Setup*"; $null = Find $w "Finish" 150; Photo "update last page"; Names $w
            $null = Press $w "Finish"; Start-Sleep 8; Names (Window "Synnax Core")
        }
        "the installer refuses an older Core" {
            Installer $old; Start-Sleep 25; Photo "refused"
            Get-Process | Where-Object { $_.MainWindowTitle -like "Synnax Setup*" } | ForEach-Object { Names (Window "Synnax Setup*") }
            Type-In "{ENTER}"; Start-Sleep 2; Photo "refused details"; Names (Window "Synnax Setup*")
            Get-Process | Where-Object { $_.MainWindowTitle -like "Synnax Setup*" } | Stop-Process -Force
        }
        "the tool goes back" {
            Do-It "Go back to*"; Photo "go back question"; Names (Window "Synnax Core")
            Core "update", "undo", "--yes"; Start-Sleep 5
        }
        "the tool refuses a Core that Synnax did not sign" { Core "update", "--file", $file, "--signed" }
        "Windows uninstalls the Core" {
            Start-Sleep 5; Photo "settings"
            Start-Process "$program\uninstall.exe"; Start-Sleep 4; $w = Window "Synnax Uninstall*"; Photo "uninstaller"; Names $w
            $null = Press $w "Uninstall"; $null = Find $w "Close" 90; Photo "uninstaller done"; $null = Press $w "Close"
        }
        "the installer updates Core 0.62.1" {
            Installer $old; $w = Window "Synnax Setup*"; $null = Find $w "Finish" 180; Photo "from 0.62 last page"; Names $w
            $null = Press $w "Finish"; Start-Sleep 12; Names (Window "Synnax Core")
        }
    }
    Photo $title
    if ($env:DIE_AFTER -eq $title) { Write-Host "dying now"; Stop-Process -Id $PID -Force }
}
