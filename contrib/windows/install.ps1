<#
 cpm on Windows: start at logon via Task Scheduler (no extra software).
 Run in PowerShell:   .\install.ps1 -Exe "C:\Tools\cpm-tray.exe" -Mode Tray
                      .\install.ps1 -Exe "C:\Tools\cpm.exe"      -Mode Server
                      .\install.ps1 -Remove
 Tray mode needs the tray build (windowsgui, no console window). Server mode is a console
 program; it runs hidden through powershell. A plain "sc.exe create" service does NOT work:
 cpm does not speak the Windows service protocol (error 1053). For a true service use NSSM
 (see docs/SERVICE.md).
#>
param(
  [string]$Exe,
  [ValidateSet("Tray","Server")][string]$Mode = "Tray",
  [switch]$Remove
)
$name = "cpm"
if ($Remove) { schtasks /Delete /TN $name /F; exit $LASTEXITCODE }
if (-not $Exe -or -not (Test-Path $Exe)) { Write-Error "-Exe must point to an existing cpm executable"; exit 1 }
$Exe = (Resolve-Path $Exe).Path
if ($Mode -eq "Tray") {
  $action = New-ScheduledTaskAction -Execute $Exe -Argument "tray"
} else {
  $action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument "-NoProfile -WindowStyle Hidden -Command `"& '$Exe' serve`""
}
$trigger  = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero)
Register-ScheduledTask -TaskName $name -Action $action -Trigger $trigger -Settings $settings -Force | Out-Null
Start-ScheduledTask -TaskName $name
Write-Host "Installed task '$name' ($Mode). Remove with: .\install.ps1 -Remove"
