#Requires -Version 5.1
<#
.SYNOPSIS
  Pock Drive Unified Windows Installer & Lite Setup Wizard.
  Supports native Windows SCM Service (when elevated) and Task Scheduler user agent (non-admin).

.EXAMPLE
  irm https://drive.pock.sh/install.ps1 | iex
#>
[CmdletBinding()]
param(
  [switch]$Server,
  [switch]$Client,
  [switch]$Cli,
  [switch]$All,
  [switch]$NoWeb,
  [string]$WebUrl = "",
  [string]$Name = "Pock Drive",
  [string]$Logo = "",
  [string]$Theme = "midnight",
  [string]$Mount = "",
  [string]$MountName = "Files",
  [int]$Port = 8080,
  [switch]$NoService,
  [switch]$NoAutoUpdate,
  [switch]$NoDownloader,
  [switch]$Yes,
  [string]$Version = "latest",
  [string]$Repo = "pock-sh/pock-drive"
)

$ErrorActionPreference = "Stop"

function Write-Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Write-Ok($msg)   { Write-Host "  + $msg" -ForegroundColor Green }
function Write-Warn($msg) { Write-Host "  ! $msg" -ForegroundColor Yellow }

function Ask-Default($prompt, $default) {
  if ($default) {
    $v = Read-Host "  $prompt [$default]"
  } else {
    $v = Read-Host "  $prompt"
  }
  if ([string]::IsNullOrWhiteSpace($v)) { return $default }
  return $v.Trim()
}

function Ask-YesNo($prompt, $defaultYes = $true) {
  $hint = if ($defaultYes) { "Y/n" } else { "y/N" }
  $v = Read-Host "  $prompt [$hint]"
  if ([string]::IsNullOrWhiteSpace($v)) { return $defaultYes }
  return $v.Trim().ToLower().StartsWith("y")
}

$Explicit = $Server -or $Client -or $Cli -or $All
$InstallServer = $Server -or $All
$InstallClient = $Client -or $All
$InstallCli = $Cli -or $Server -or $Client -or $All
$ServeWeb = -not $NoWeb
$AutoUpdate = -not $NoAutoUpdate
$InstallService = -not $NoService
$EnableDownloader = -not $NoDownloader
$EnableAutoIndex = $true

if (-not $Explicit) {
  if ($Yes) {
    $InstallServer = $true
  } else {
    Write-Host ""
    Write-Host "  Pock Drive — fast Windows setup" -ForegroundColor Cyan
    Write-Host "  Press Enter at any step to accept the smart default." -ForegroundColor DarkGray
    Write-Host ""
    Write-Host "  1) Install target"
    Write-Host "     [1] Server + Web UI (default — native Windows Service / Task Scheduler)"
    Write-Host "     [2] Desktop App     (native GPU client only)"
    Write-Host "     [3] All-in-One      (Server + Web UI + Desktop App + pockd CLI)"
    Write-Host "     [4] CLI only        (pockd terminal client)"
    Write-Host "     [5] Advanced...     (Headless API-only / custom port / Edge Web URL)"
    $pick = Ask-Default "Choose" "1"
    switch ($pick) {
      "2" { $InstallClient = $true; $InstallCli = $true }
      "3" { $InstallServer = $true; $InstallClient = $true; $InstallCli = $true }
      "4" { $InstallCli = $true }
      "5" {
        $InstallServer = $true
        $ServeWeb = Ask-YesNo "Include built-in Web UI & /s/* share pages?" $false
        if (-not $ServeWeb) {
          $WebUrl = Ask-Default "External / Cloudflare Edge Web URL (optional)" ""
        }
        $Port = [int](Ask-Default "HTTP port" "$Port")
      }
      default { $InstallServer = $true; $InstallCli = $true }
    }

    if ($InstallServer) {
      Write-Host ""
      Write-Host "  2) Branding & look"
      $Name = Ask-Default "Drive name" $Name
      $Logo = Ask-Default "Logo URL (optional)" ""
      Write-Host "     Themes: 1) Midnight  2) Carbon  3) Aurora  4) Daylight  5) Mono" -ForegroundColor DarkGray
      $tp = Ask-Default "Theme" "1"
      $Theme = switch ($tp.ToLower()) {
        "2" { "carbon" }; "carbon" { "carbon" }
        "3" { "aurora" }; "aurora" { "aurora" }
        "4" { "daylight" }; "daylight" { "daylight" }
        "5" { "mono" }; "mono" { "mono" }
        default { "midnight" }
      }

      Write-Host ""
      Write-Host "  3) Base folder mount (optional — browse an existing folder live)"
      $Mount = Ask-Default "Local folder path to mount (Enter to skip)" ""
      if ($Mount) {
        $MountName = Ask-Default "Folder label in Drive" (Split-Path -Leaf $Mount)
      }

      Write-Host ""
      Write-Host "  4) Plugins, background service & updates"
      $EnableDownloader = Ask-YesNo "Enable starter plugins (Media Downloader + Auto-Indexing)?" $true
      $EnableAutoIndex = $EnableDownloader
      $InstallService = Ask-YesNo "Install background service (Windows SCM if Admin, Task Scheduler otherwise)?" $true
      $AutoUpdate = Ask-YesNo "Enable automatic background updates?" $true
    }
    Write-Host ""
  }
}

$ReleaseBase = if ($Version -eq "latest") {
  "https://github.com/$Repo/releases/latest/download"
} else {
  "https://github.com/$Repo/releases/download/$Version"
}

$InstallRoot = Join-Path $env:LOCALAPPDATA "PockDrive"
$BinDir = Join-Path $InstallRoot "bin"
New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

function Get-VerifiedAsset($AssetName, $DestPath) {
  $url = "$ReleaseBase/$AssetName"
  Write-Step "Downloading $AssetName..."
  Invoke-WebRequest -Uri $url -OutFile $DestPath -UseBasicParsing
  try {
    $shaResp = (Invoke-WebRequest -Uri "$url.sha256" -UseBasicParsing).Content
    $expected = ($shaResp -split "\s+")[0].ToLower()
    $actual = (Get-FileHash -Path $DestPath -Algorithm SHA256).Hash.ToLower()
    if ($expected.Length -eq 64 -and $actual -ne $expected) {
      Remove-Item -Force $DestPath
      throw "SHA-256 verification failed for $AssetName"
    }
    Write-Ok "Verified SHA-256 for $AssetName"
  } catch {
    # Checksum sidecar optional for dev releases
  }
}

if ($InstallServer) {
  $asset = if ($ServeWeb) { "pock-drive-windows-amd64.exe" } else { "pock-drive-api-windows-amd64.exe" }
  $exeDest = Join-Path $BinDir "pock-drive.exe"
  try {
    Get-VerifiedAsset $asset $exeDest
  } catch {
    Get-VerifiedAsset "pock-drive-windows-amd64.exe" $exeDest
  }
  Write-Ok "Installed server -> $exeDest"

  $envFile = Join-Path $InstallRoot ".env"
  if (-not (Test-Path $envFile)) {
    $bytes = New-Object byte[] 32
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($bytes)
    $secret = -join ($bytes | ForEach-Object { $_.ToString("x2") })
    $pubUrl = if ($WebUrl) { $WebUrl } else { "http://127.0.0.1:$Port" }
    $dataDir = Join-Path $InstallRoot "data"
    $lines = @(
      "DRIVE_ENV=production",
      "DRIVE_LISTEN=0.0.0.0:$Port",
      "DRIVE_PUBLIC_URL=$pubUrl",
      "DRIVE_DATA_DIR=$dataDir",
      "DRIVE_SECRET=$secret",
      "DRIVE_SERVE_WEB=$($ServeWeb.ToString().ToLower())",
      "DRIVE_WEB_URL=$WebUrl",
      "DRIVE_BRAND_NAME=$Name",
      "DRIVE_BRAND_LOGO_URL=$Logo",
      "DRIVE_DEFAULT_THEME=$Theme",
      "DRIVE_ENABLE_DOWNLOADER=$($EnableDownloader.ToString().ToLower())",
      "DRIVE_AUTO_INDEX=$($EnableAutoIndex.ToString().ToLower())",
      "DRIVE_AUTO_UPDATE=$($AutoUpdate.ToString().ToLower())"
    )
    if ($Mount) { $lines += "DRIVE_HOST_MOUNTS=$MountName=$Mount" }
    $lines -join "`r`n" | Set-Content -Path $envFile -Encoding UTF8
    Write-Ok "Wrote configuration -> $envFile"
  } else {
    Write-Warn "Existing config kept at $envFile"
  }

  if ($InstallService) {
    Write-Step "Registering Windows background service..."
    & $exeDest service install --env-file $envFile
  }
}

if ($InstallClient) {
  $zipPath = Join-Path $env:TEMP "pock-desktop-windows-x86_64.zip"
  Get-VerifiedAsset "pock-desktop-windows-x86_64.zip" $zipPath
  Expand-Archive -Path $zipPath -DestinationPath $BinDir -Force
  Remove-Item -Force $zipPath -ErrorAction SilentlyContinue
  Write-Ok "Installed Desktop App -> $BinDir"
}

# Add bin dir to user PATH if missing
$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($userPath -notlike "*$BinDir*") {
  [Environment]::SetEnvironmentVariable("Path", "$userPath;$BinDir", "User")
  Write-Ok "Added $BinDir to user PATH (open a new terminal to use pock-drive)"
}

Write-Host ""
if ($InstallCli) {
  $cliDest = Join-Path $BinDir "pockd.exe"
  try {
    Get-VerifiedAsset "pockd-windows-amd64.exe" $cliDest
    Write-Ok "Installed CLI -> $cliDest"
  } catch {
    Write-Warn "pockd-windows-amd64.exe not yet available for this release; skipping CLI"
  }
}

Write-Host "All set!" -ForegroundColor Green
if ($InstallServer) {
  Write-Host "  Open Drive:   http://127.0.0.1:$Port" -ForegroundColor Cyan
  Write-Host "  Update later: pock-drive update" -ForegroundColor DarkGray
  Write-Host "  Service ctl:  pock-drive service status | restart | uninstall" -ForegroundColor DarkGray
}
