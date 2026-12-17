#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"

exec python3 - <<'PY'
import re
import subprocess
import sys
from pathlib import Path

EXCLUDED = {
    "AGENTS.md",
    "scripts/check_no_abs_paths.sh",
    "scripts/test.ps1",
}

SHEBANG_RE = re.compile(r"^#!/usr/bin/env\b")
URL_RE = re.compile(r"\b(?:https?|wss?|ftp)://[^\s\"'<>`)]*")
ABS_PATH_RE = re.compile(
    r"(?<![A-Za-z0-9_.$})\]-])(?:/(?:Users|Library|Applications|opt|usr|etc|var|tmp)/|[A-Za-z]:[/\\](?:Users|Program Files|Windows)[/\\])"
)

raw_list = subprocess.check_output(["git", "ls-files", "-z"])
files = [f for f in raw_list.decode("utf-8", errors="surrogateescape").split("\0") if f]

violations = []
scanned = 0

for rel in files:
    if rel in EXCLUDED:
        continue
    path = Path(rel)
    if path.is_symlink() or not path.is_file():
        continue
    data = path.read_bytes()
    if b"\x00" in data:
        continue
    scanned += 1
    text = data.decode("utf-8", errors="replace")
    for lineno, line in enumerate(text.splitlines(), start=1):
        if SHEBANG_RE.match(line.lstrip()):
            continue
        cleaned = URL_RE.sub("", line)
        if ABS_PATH_RE.search(cleaned):
            violations.append(f"{rel}:{lineno}: {line.strip()}")

if violations:
    for hit in violations:
        print(hit, file=sys.stderr)
    print(
        f"FAIL: found {len(violations)} hardcoded absolute path(s) across {scanned} tracked files.",
        file=sys.stderr,
    )
    sys.exit(1)

print(f"OK: no hardcoded absolute paths found across {scanned} tracked files.")
PY
