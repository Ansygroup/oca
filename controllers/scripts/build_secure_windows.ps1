$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repoRoot = Split-Path $PSScriptRoot -Parent
Set-Location $repoRoot

function Invoke-Checked {
    param([string]$Program, [string[]]$Arguments)
    & $Program @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$Program failed with exit code $LASTEXITCODE"
    }
}

$vswhere = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio\Installer\vswhere.exe'
if (-not (Test-Path $vswhere)) {
    throw 'The Windows runner needs Visual Studio Build Tools with the x64 C++ tools and Windows SDK.'
}
$vsRoot = & $vswhere -latest -products '*' -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
if ($LASTEXITCODE -ne 0 -or -not $vsRoot) {
    throw 'No MSVC x64 toolchain was found on the Windows runner.'
}
$vcvars = Join-Path $vsRoot 'VC\Auxiliary\Build\vcvars64.bat'
$environment = & $env:ComSpec /d /c "call `"$vcvars`" >nul && set"
if ($LASTEXITCODE -ne 0) { throw 'MSVC environment initialization failed.' }
foreach ($line in $environment) {
    if ($line -match '^([^=]+)=(.*)$') {
        [Environment]::SetEnvironmentVariable($matches[1], $matches[2], 'Process')
    }
}
foreach ($program in @('cl.exe', 'nmake.exe', 'cmake.exe', 'ctest.exe', 'git.exe')) {
    if (-not (Get-Command $program -ErrorAction SilentlyContinue)) {
        throw "The Windows runner is missing $program. Install MSVC, the Windows SDK, CMake, and Git."
    }
}
$env:DISTUTILS_USE_SDK = '1'
$env:MSSdk = '1'

$runtime = Join-Path $repoRoot 'build\secure-python'
Invoke-Checked 'python' @('scripts\prepare_windows_runtime.py', $runtime)
$python = Join-Path $runtime 'python\python.exe'
$tools = Join-Path $repoRoot 'build\windows-build-tools'
Invoke-Checked $python @('-m', 'venv', $tools)
$buildPython = Join-Path $tools 'Scripts\python.exe'
# Pillow's setup imports pybind11.setup_helpers before building its C modules.
Invoke-Checked $buildPython @('-m', 'pip', 'install', 'setuptools==79.0.1', 'wheel==0.45.1', 'pybind11==3.0.1')
$nativeBuild = Join-Path $repoRoot 'build\windows-native'
Invoke-Checked $buildPython @('scripts\build_secure_windows.py', $nativeBuild)

$env:PATH = "$(Split-Path $python);$(Join-Path $runtime 'python\Scripts');$env:PATH"
$env:NOCA_NATIVE_PREFIX = Join-Path $nativeBuild 'native'
$env:PYTHONPATH = "$(Join-Path $nativeBuild 'stdlib');$env:PYTHONPATH"
$env:PIP_CONSTRAINT = Join-Path $nativeBuild 'constraints.txt'
$env:SKIP_PLAYWRIGHT_BROWSER_INSTALL = '1'
Write-Host 'Patched Windows runtime modules and wheels are ready for service packaging.'
