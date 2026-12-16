$ErrorActionPreference = "Stop"

$RootDir = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
Push-Location $RootDir

try {
    Write-Host "==> Checking for hardcoded absolute paths..."
    $checkScript = @'
const fs = require("fs");
const { execSync } = require("child_process");

const excluded = new Set([
  "AGENTS.md",
  "scripts/check_no_abs_paths.sh",
  "scripts/test.ps1",
]);
const shebangRe = /^#!\/usr\/bin\/env\b/;
const urlRe = /\b(?:https?|wss?|ftp):\/\/[^\s"'<>`)]*/g;
const absPathRe = /(?<![A-Za-z0-9_.$})\]-])(?:\/(?:Users|Library|Applications|opt|usr|etc|var|tmp)\/|[A-Za-z]:[\\\/](?:Users|Program Files|Windows)[\\\/])/;

const files = execSync("git ls-files -z").toString("utf8").split("\0").filter(Boolean);
const violations = [];
let scanned = 0;

for (const rel of files) {
  if (excluded.has(rel) || !fs.existsSync(rel) || fs.statSync(rel).isDirectory()) {
    continue;
  }
  const buf = fs.readFileSync(rel);
  if (buf.includes(0)) continue;
  scanned++;
  const lines = buf.toString("utf8").split(/\r?\n/);
  lines.forEach((line, idx) => {
    if (shebangRe.test(line.trimStart())) return;
    if (absPathRe.test(line.replace(urlRe, ""))) {
      violations.push(`${rel}:${idx + 1}: ${line.trim()}`);
    }
  });
}

if (violations.length > 0) {
  console.error(violations.join("\n"));
  console.error(`FAIL: found ${violations.length} hardcoded absolute path(s) across ${scanned} tracked files.`);
  process.exit(1);
}
console.log(`OK: no hardcoded absolute paths found across ${scanned} tracked files.`);
'@
    if (Get-Command node -ErrorAction SilentlyContinue) {
        $checkScript | & node
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    } elseif (Get-Command bun -ErrorAction SilentlyContinue) {
        $checkScript | & bun -
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    } else {
        throw "node or bun is required in PATH for path hygiene check"
    }

    Write-Host "==> Running Go tests (CGO_ENABLED=0)..."
    $env:CGO_ENABLED = "0"
    & go test ./...
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    $SidecarCargo = Join-Path $RootDir "sidecar\windows\Cargo.toml"
    if (Test-Path $SidecarCargo) {
        Write-Host "==> Running Windows sidecar Cargo tests..."
        Push-Location (Join-Path $RootDir "sidecar\windows")
        try {
            & cargo test
            if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
        } finally {
            Pop-Location
        }
    }
} finally {
    Pop-Location
}
