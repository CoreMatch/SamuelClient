#!/usr/bin/env bash
# Run on the Linux signing host after peer-release.sh has sealed Arena.
# linux-release.sh <signed-arena-directory> <arena-tag> <new-output-directory>
set -euo pipefail
[[ $# == 3 && $2 =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
arena=$(realpath "$1/MatchCoreArenaClient")
arena_version=${2#v}
mkdir -m 700 "$3"
out=$(realpath "$3")
cd "$(dirname "$0")/.."
repo=$PWD
arena_repo=$(realpath ../MatchCoreArena-Client)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
version=$(tr -d '[:space:]' < VERSION)
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
key=${HA_PEER_KEY:-$HOME/.local/share/ha-release/peer-release}
rpm_gnupg=${HA_RPM_GNUPGHOME:-$HOME/.local/share/ha-release/rpm-gnupg}
rpm_key_name=${HA_RPM_GPG_NAME:-Armorial Release Signing}
command -v rpmsign >/dev/null || { echo "rpmsign is required to sign RPM packages" >&2; exit 1; }
gpg --homedir "$rpm_gnupg" --list-secret-keys "$rpm_key_name" >/dev/null 2>&1 \
  || { echo "RPM signing key not found in $rpm_gnupg" >&2; exit 1; }
export PATH="$(go env GOPATH)/bin:$PATH"
(cd desktopipc && go build -o "$work/signpeer" ./cmd/signpeer)
"$work/signpeer" --verify "$arena" MatchCoreArena "v$arena_version" linux-amd64

# A system install updates through its package manager. The portable build
# would try to replace a root-owned executable in /usr/bin.
bash packaging/build-rw.sh
mkdir -p frontend/dist
touch frontend/dist/.gitkeep
wails generate module
npm --prefix frontend run build
wails build -platform linux/amd64 -m -s -skipbindings -o SamuelClient-linux-package \
  -ldflags "-X main.version=v$version -X main.packageFormat=linux"
sc=$work/samuel-client
install -m755 build/bin/SamuelClient-linux-package "$sc"
"$work/signpeer" "$sc" SamuelClient "v$version" linux-amd64 < "$key"
"$work/signpeer" --verify "$sc" SamuelClient "v$version" linux-amd64

package_rpm() {
  local project=$1 name=$2 image=$3 ver=$4
  local top="$work/$name-rpm"
  local spec="$project/packaging/rpm/$name.spec"
  local desktop="$project/packaging/rpm/$name.desktop"
  desktop-file-validate "$desktop"
  mkdir -p "$top/SOURCES"
  install -m755 "$image" "$top/SOURCES/$name"
  install -m644 "$project/LICENSE" "$desktop" "$top/SOURCES/"
  if [[ $name == samuel-client ]]; then
    install -m644 brand/png/samuel-client-symbol-primary-color-256.png "$top/SOURCES/$name.png"
  fi
  rpmbuild -bb "$spec" --define "_topdir $top" --define "app_version $ver" --define 'app_release 1'
  local packages=("$top"/RPMS/*/"$name"-*.rpm)
  [[ ${#packages[@]} == 1 ]]
  rpm2cpio "${packages[0]}" | cpio -i --quiet --to-stdout "./usr/bin/$name" | cmp - "$image"
  rpmsign \
    --define "_gpg_path $rpm_gnupg" \
    --define "_gpg_name $rpm_key_name" \
    --define "_gpg_sign_cmd_extra_args --batch --pinentry-mode loopback --passphrase ''" \
    --addsign "${packages[0]}"
  cp "${packages[0]}" "$out/"
}
package_rpm "$repo" samuel-client "$sc" "$version"
package_rpm "$arena_repo" matchcorearena-client "$arena" "$arena_version"

deb="$out/samuel-client_${version}-1_amd64.deb"
sed "s|src: build/bin/SamuelClient$|src: $sc|" packaging/deb/nfpm.yaml > "$work/deb.yaml"
PACKAGE_VERSION=$version PACKAGE_RELEASE=1 nfpm package --config "$work/deb.yaml" --packager deb --target "$deb"
member=$(ar t "$deb" | grep '^data\.tar\.')
ar p "$deb" "$member" > "$work/$member"
tar -xOf "$work/$member" --wildcards '*/bin/samuel-client' | cmp - "$sc"
gpg --homedir "$rpm_gnupg" --armor --export "$rpm_key_name" > "$out/RPM-GPG-KEY-corematch.asc"
verify_db="$work/rpmdb"
mkdir -p "$verify_db"
rpm --dbpath "$verify_db" --import "$out/RPM-GPG-KEY-corematch.asc"
for package in "$out"/*.rpm; do
  rpmkeys --dbpath "$verify_db" --checksig "$package"
done
(cd "$out" && sha256sum ./*.rpm ./*.deb ./*.asc > SHA256SUMS && sha256sum -c SHA256SUMS)
