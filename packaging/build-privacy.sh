#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")/.."
tmp="$(mktemp -d)"
trap 'unlink "$tmp/dev/mcnb/samuel/RealmsPrivacy.class"; rmdir "$tmp/dev/mcnb/samuel" "$tmp/dev/mcnb" "$tmp/dev" "$tmp"' EXIT
javac --release 8 -g:none -d "$tmp" packaging/RealmsPrivacy.java
python3 - "$tmp" <<'PY'
from pathlib import Path
from zipfile import ZipFile, ZipInfo
import sys

with ZipFile("internal/services/assets/realms-privacy.jar", "w") as jar:
    jar.writestr(ZipInfo("META-INF/MANIFEST.MF"), "Manifest-Version: 1.0\r\nPremain-Class: dev.mcnb.samuel.RealmsPrivacy\r\n\r\n")
    jar.writestr(ZipInfo("dev/mcnb/samuel/RealmsPrivacy.class"), (Path(sys.argv[1]) / "dev/mcnb/samuel/RealmsPrivacy.class").read_bytes())
PY
