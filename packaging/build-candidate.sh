#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

format=${1:-}
case "$format" in
    deb) platform=linux/amd64 ;;
    app) platform=darwin/universal ;;
    *) echo "Usage: bash packaging/build-candidate.sh deb|app" >&2; exit 2 ;;
esac

version="$(tr -d '[:space:]' < VERSION)"
version="${version#v}"
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "Expected VERSION to contain X.Y.Z." >&2
    exit 1
fi

wails_version="$(go list -m -f '{{.Version}}' github.com/wailsapp/wails/v2)"
go install "github.com/wailsapp/wails/v2/cmd/wails@$wails_version"
go_bin="$(go env GOBIN)"
go_bin="${go_bin:-$(go env GOPATH)/bin}"

if [[ $format == deb ]]; then
    bash packaging/build-rw.sh
fi
mkdir -p frontend/dist
touch frontend/dist/.gitkeep
"$go_bin/wails" generate module
npm ci --prefix ha-ui
npm ci --prefix frontend
npm run build --prefix frontend
if [[ $format == app ]]; then
    install -m 0644 brand/png/samuel-client-symbol-primary-color-1024.png build/appicon.png
fi
"$go_bin/wails" build -platform "$platform" -m -s -skipbindings \
    -ldflags "-X main.version=$version -X main.packageFormat=$format"

case "$format" in
    deb)
        GOTOOLCHAIN=go1.27.5 go install github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2
        desktop-file-validate packaging/rpm/samuel-client.desktop
        mkdir -p build/bin/deb
        export PACKAGE_VERSION="$version"
        export PACKAGE_RELEASE="0.candidate.${GITHUB_RUN_ID:-0}.${GITHUB_RUN_ATTEMPT:-1}"
        package="build/bin/deb/samuel-client_${PACKAGE_VERSION}-${PACKAGE_RELEASE}_amd64.deb"
        "$go_bin/nfpm" package --config packaging/deb/nfpm.yaml --packager deb --target "$package"
        dpkg-deb --info "$package"
        dpkg-deb --contents "$package"
        ;;
    app)
        bundle="build/bin/Samuel Client.app"
        plist="$bundle/Contents/Info.plist"
        plutil -replace CFBundleVersion -string "$version" "$plist"
        plutil -replace CFBundleShortVersionString -string "$version" "$plist"
        plutil -lint "$plist"
        lipo "$bundle/Contents/MacOS/SamuelClient" -verify_arch x86_64 arm64
        codesign --force --sign - "$bundle"
        codesign --verify --strict "$bundle"
        mkdir -p build/bin/app
        ditto -c -k --keepParent "$bundle" \
            "build/bin/app/SamuelClient-v${version}-macOS-universal-unnotarized-test.app.zip"
        ;;
esac
