#!/usr/bin/env bash
# Run on the signing host. Never send the private key to CI.
# peer-release.sh <SamuelClient|MatchCoreArena> <vX.Y.Z> <candidate-dir> <output-dir> [publish]
set -euo pipefail
[[ $# == 4 || ( $# == 5 && $5 == publish ) ]] || exit 2
product=$1
version=$2
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
case "$product" in
  SamuelClient)
    repository=CoreMatch/SamuelClient
    linux=SamuelClient-$version-linux-amd64
    windows=SamuelClient-$version-windows-amd64.exe ;;
  MatchCoreArena)
    repository=CoreMatch/MatchCoreArena-Client
    linux=MatchCoreArenaClient
    windows=MatchCoreArenaClient.exe ;;
  *) exit 2 ;;
esac
input=$(realpath "$3")
mkdir -m 700 "$4"
output=$(realpath "$4")
cd "$(dirname "$0")/../desktopipc"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go build -o "$work/signpeer" ./cmd/signpeer
key=${HA_PEER_KEY:-$HOME/.local/share/ha-release/peer-release}
for os in linux windows; do
  name=${!os}
  source=$input/$name
  target=$output/$name
  [[ -f $source && ! -L $source ]]
  if [[ $os == linux ]]; then
    file -b "$source" | grep -q 'ELF 64-bit.*x86-64'
  else
    file -b "$source" | grep -q 'PE32+.*x86-64'
  fi
  install -m 755 "$source" "$target"
  "$work/signpeer" "$target" "$product" "$version" "$os-amd64" < "$key"
  "$work/signpeer" --verify "$target" "$product" "$version" "$os-amd64"
done
cd "$output"
if [[ $product == MatchCoreArena ]]; then
  tar -czf MatchCoreArenaClient-linux-amd64.tar.gz "$linux"
  tar -xOf MatchCoreArenaClient-linux-amd64.tar.gz "$linux" | cmp - "$linux"
fi
sha256sum ./* > "$work/SHA256SUMS"
mv "$work/SHA256SUMS" .
sha256sum --check SHA256SUMS
if [[ ${5:-} == publish ]]; then
  gh release create "$version" --repo "$repository" --verify-tag --generate-notes ./*
fi
