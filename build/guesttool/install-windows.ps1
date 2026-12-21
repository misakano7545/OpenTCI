# Install the OpenTCI guest agent on a Windows guest and start it at boot.
# Usage (elevated PowerShell):  .\install-windows.ps1
param([string]$InstallDir = "$env:ProgramFiles\OpenTCI\guesttool")

$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$exe = Join-Path $InstallDir 'otci-guesttool.exe'

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
Copy-Item (Join-Path $here 'otci-guesttool.exe') $exe -Force

# Ports used by the console signal channel, local WS, file server and local UI.
foreach ($p in 12376, 12377, 12378, 39601) {
    if (-not (Get-NetFirewallRule -DisplayName "OpenTCI GuestTool $p" -ErrorAction SilentlyContinue)) {
        New-NetFirewallRule -DisplayName "OpenTCI GuestTool $p" -Direction Inbound -Protocol TCP -LocalPort $p -Action Allow | Out-Null
    }
}

schtasks /Create /TN "OpenTCI GuestTool" /TR "`"$exe`" serve" /SC ONSTART /RU SYSTEM /RL HIGHEST /F | Out-Null
schtasks /Run /TN "OpenTCI GuestTool" | Out-Null

Write-Host "otci-guesttool installed: $exe"
Write-Host "data dir: $env:ProgramData\OpenTCI\guesttool ; local UI: http://127.0.0.1:39601/"
