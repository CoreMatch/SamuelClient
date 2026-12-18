#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
asm="$HOME/.m2/repository/org/ow2/asm/asm/9.7/asm-9.7.jar"
if [[ ! -f "$asm" ]]; then
  asm="$(mktemp)"
  trap 'rm -f "$asm"' EXIT
  path=org/ow2/asm/asm/9.7/asm-9.7.jar
  curl -fsSL --retry 1 --max-time 30 -o "$asm" "https://repo.maven.apache.org/maven2/$path" ||
    curl -fsSL --retry 2 --max-time 30 -o "$asm" "https://maven-central.storage-download.googleapis.com/maven2/$path"
fi
echo "adf46d5e34940bdf148ecdd26a9ee8eea94496a72034ff7141066b3eea5c4e9d  $asm" | sha256sum -c -
bash injector/ci/build-ci.sh "$asm"
install -m 0644 injector/injector/build/ci-rw-mod-injector.jar internal/games/rw/game/agent/rw.jar
