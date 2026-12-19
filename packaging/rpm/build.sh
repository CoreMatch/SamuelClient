#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."

version="$(tr -d '[:space:]' < VERSION)"
version="${version#v}"
release="0.${GITHUB_RUN_NUMBER:-1}"
if [[ ${GITHUB_REF_TYPE:-} == tag ]]; then
    if [[ $GITHUB_REF_NAME != "v$version" ]]; then
        echo "Release tag $GITHUB_REF_NAME must match VERSION (v$version)." >&2
        exit 1
    fi
    release=1
fi
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "Expected VERSION to contain X.Y.Z." >&2
    exit 1
fi

wails_version="$(go list -m -f '{{.Version}}' github.com/wailsapp/wails/v2)"
go install "github.com/wailsapp/wails/v2/cmd/wails@$wails_version"
go_bin="$(go env GOBIN)"
go_bin="${go_bin:-$(go env GOPATH)/bin}"

npm ci --prefix ha-ui
npm ci --prefix frontend
bash packaging/build-rw.sh

# Wails compiles the Go module to generate bindings before building the frontend.
mkdir -p frontend/dist
touch frontend/dist/.gitkeep
"$go_bin/wails" generate module
npm run build --prefix frontend
"$go_bin/wails" build -m -s -skipbindings -ldflags "-X main.version=$version -X main.packageFormat=rpm"

rpm_root="$(mktemp -d)"
trap 'rm -rf "$rpm_root"' EXIT
mkdir -p "$rpm_root/SOURCES" build/bin/rpm
install -m 0755 build/bin/SamuelClient "$rpm_root/SOURCES/samuel-client"
install -m 0644 LICENSE packaging/rpm/samuel-client.desktop "$rpm_root/SOURCES/"
install -m 0644 brand/png/samuel-client-symbol-primary-color-256.png "$rpm_root/SOURCES/samuel-client.png"
desktop-file-validate "$rpm_root/SOURCES/samuel-client.desktop"

rpmbuild -bb packaging/rpm/samuel-client.spec \
    --define "_topdir $rpm_root" \
    --define "app_version $version" \
    --define "app_release $release"

package=("$rpm_root"/RPMS/*/samuel-client-*.rpm)
rpm --checksig --nosignature "${package[@]}"
rpm -qpl "${package[@]}"
cp "${package[@]}" build/bin/rpm/
