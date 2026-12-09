#!/bin/sh
# Builds a release of reprise for this computer's OS into dist/. Run `make web` first.
#   build/package.sh VERSION            macOS: Reprise.app (Apple silicon + Intel) in a zip
#   build/package.sh VERSION ARCH       Linux or Windows: the program in an archive
set -eu
version=${1:?version, like 0.3.0}
cd "$(dirname "$0")/.."
mkdir -p dist
ldflags="-s -w -X main.version=$version"

case "$(uname -s)" in
Darwin)
  export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0
  app=dist/Reprise.app
  rm -rf "$app" && mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  for arch in arm64 amd64; do
    GOARCH=$arch go build -trimpath -ldflags "$ldflags" -o "dist/reprise-$arch" ./cmd/reprise
  done
  lipo -create -output "$app/Contents/MacOS/reprise" dist/reprise-arm64 dist/reprise-amd64
  rm dist/reprise-arm64 dist/reprise-amd64
  sed "s/VERSION/$version/g" build/Info.plist > "$app/Contents/Info.plist"
  cp build/reprise.icns "$app/Contents/Resources/"
  # ad-hoc signature: Apple silicon runs nothing unsigned (not notarized: see the install guide)
  codesign --force --deep --sign - "$app"
  ditto -c -k --norsrc --noextattr --keepParent "$app" "dist/reprise_${version}_macos.zip"
  ;;
Linux)
  arch=${2:?arch}
  CGO_ENABLED=1 go build -trimpath -ldflags "$ldflags" -o dist/reprise ./cmd/reprise
  tar -C dist -czf "dist/reprise_${version}_linux_${arch}.tar.gz" reprise
  rm dist/reprise
  ;;
*)
  arch=${2:?arch}
  # reprise.exe opens the app with no console window (Claude still runs it over pipes);
  # reprise-cli.exe is the same program for terminals
  CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags -H windowsgui" -o dist/reprise.exe ./cmd/reprise
  CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o dist/reprise-cli.exe ./cmd/reprise
  (cd dist && 7z a -tzip "reprise_${version}_windows_${arch}.zip" reprise.exe reprise-cli.exe >/dev/null)
  rm dist/reprise.exe dist/reprise-cli.exe
  ;;
esac
