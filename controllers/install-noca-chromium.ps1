$ErrorActionPreference = "Stop"

$BrowserRoot = if ($env:NOCA_BROWSER_ROOT) { $env:NOCA_BROWSER_ROOT } else { "C:\noca-browsers" }
$ChromiumUrl = if ($env:NOCA_CHROMIUM_URL) { $env:NOCA_CHROMIUM_URL } else { "https://download-chromium.appspot.com/dl/Win_x64?type=snapshots" }

$InstallRoot = Join-Path $BrowserRoot "chromium"
$ChromeExe = Join-Path $InstallRoot "chrome-win\chrome.exe"
$ZipPath = Join-Path $BrowserRoot "chromium-win64.zip"
$TempExtract = Join-Path $BrowserRoot "chromium-extract"
$ProfileDir = Join-Path $BrowserRoot "profile\default"

New-Item -ItemType Directory -Force -Path $BrowserRoot | Out-Null

if (Test-Path $ChromeExe) {
    Write-Host "Chromium already installed: $ChromeExe"
} else {
    Write-Host "Downloading Chromium to $ZipPath..."
    Remove-Item -Force $ZipPath -ErrorAction SilentlyContinue

    $previousProgressPreference = $ProgressPreference
    $ProgressPreference = "SilentlyContinue"
    try {
        Invoke-WebRequest -Uri $ChromiumUrl -OutFile $ZipPath -UseBasicParsing
    } finally {
        $ProgressPreference = $previousProgressPreference
    }

    if (-not (Test-Path $ZipPath)) {
        throw "Download failed: $ZipPath missing"
    }

    Write-Host "Extracting Chromium..."
    Remove-Item -Recurse -Force $TempExtract -ErrorAction SilentlyContinue
    New-Item -ItemType Directory -Force -Path $TempExtract | Out-Null
    Expand-Archive -Path $ZipPath -DestinationPath $TempExtract -Force

    $ExtractedChrome = Get-ChildItem -Path $TempExtract -Recurse -Filter "chrome.exe" |
        Where-Object { $_.FullName -match "\\chrome-win\\chrome\.exe$" } |
        Select-Object -First 1

    if (-not $ExtractedChrome) {
        throw "Could not find chrome-win\chrome.exe after extraction"
    }

    Write-Host "Installing Chromium to $InstallRoot..."
    Remove-Item -Recurse -Force $InstallRoot -ErrorAction SilentlyContinue
    New-Item -ItemType Directory -Force -Path $InstallRoot | Out-Null

    $ChromeWinDir = Split-Path $ExtractedChrome.FullName -Parent
    Copy-Item -Recurse -Force $ChromeWinDir (Join-Path $InstallRoot "chrome-win")

    if (-not (Test-Path $ChromeExe)) {
        throw "Install failed: $ChromeExe missing"
    }

    Remove-Item -Recurse -Force $TempExtract -ErrorAction SilentlyContinue
    Remove-Item -Force $ZipPath -ErrorAction SilentlyContinue
}

New-Item -ItemType Directory -Force -Path $ProfileDir | Out-Null

Write-Host "Chromium ready: $ChromeExe"
