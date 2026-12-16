param(
    [ValidateSet("debug", "release")]
    [string]$Config = "release"
)

$ErrorActionPreference = "Stop"

$RootDir = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$BinDir = Join-Path $RootDir "bin"
$WebDistDir = Join-Path $RootDir "cmd\hachimi\webdist"

New-Item -ItemType Directory -Force -Path $BinDir, $WebDistDir | Out-Null

function Require-Tool([string]$Name, [string]$Hint) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "$Name is required in PATH ($Hint)"
    }
}

Require-Tool "bun" "to build frontend/"
Require-Tool "go" "to build cmd/hachimi"
Require-Tool "cargo" "to build sidecar/windows"

Write-Host "==> Building frontend into cmd/hachimi/webdist..."
Push-Location (Join-Path $RootDir "frontend")
try {
    & bun run build
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} finally {
    Pop-Location
}

Write-Host "==> Building Windows sidecar ($Config)..."
$SidecarDir = Join-Path $RootDir "sidecar\windows"
Push-Location $SidecarDir
try {
    if ($Config -eq "release") {
        & cargo build --release
    } else {
        & cargo build
    }
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} finally {
    Pop-Location
}

$SidecarSrc = Join-Path $SidecarDir (Join-Path "target" (Join-Path $Config "hachimi-display-win.exe"))
if (-not (Test-Path $SidecarSrc)) {
    throw "Expected sidecar binary not found: $SidecarSrc"
}
Copy-Item -Force $SidecarSrc (Join-Path $BinDir "hachimi-display-win.exe")

Write-Host "==> Building HachimiLive host binaries (CGO_ENABLED=0)..."
Push-Location $RootDir
try {
    $env:CGO_ENABLED = "0"
    & go build -o (Join-Path $BinDir "hachimi.exe") ./cmd/hachimi
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    & go build -o (Join-Path $BinDir "hachimi-bench.exe") ./cmd/hachimi-bench
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} finally {
    Pop-Location
}

Write-Host "Built artifacts in $BinDir"
