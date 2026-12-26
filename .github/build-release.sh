#!/usr/bin/env bash
# Builds what a release publishes, in dist/: one archive and one list of
# components (CycloneDX) per platform, and SHA256SUMS. Publishes nothing.
#   .github/build-release.sh v0.1.0
set -euo pipefail
version=${1:?version, for example v0.1.0}
cd "$(dirname "$0")/.."
[ ! -e dist ] || { echo "dist/ already exists: remove it first" >&2; exit 1; }

tools=$(mktemp -d)
trap 'rm -rf "$tools"' EXIT
GOBIN=$tools go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.12.0

mkdir dist
for target in linux/amd64 linux/arm64 windows/amd64; do
  os=${target%/*}; arch=${target#*/}
  name="cairn_${version}_${os}_${arch}"
  mkdir "dist/$name"
  bin=cairn; [ "$os" = windows ] && bin=cairn.exe
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/kenyrb974/cairn/internal/cli.Version=${version}" \
    -o "dist/$name/$bin" ./cmd/cairn
  "$tools/cyclonedx-gomod" bin -json -std -licenses -version "$version" -output "dist/$name.cdx.json" "dist/$name/$bin"
  cp LICENSE NOTICE THIRD-PARTY-LICENSES README.md README.en.md cairn.example.json finance.example.json tasks.example.json "dist/$name/"
  cp -r deploy "dist/$name/deploy"
  if [ "$os" = windows ]; then
    (cd dist && zip -qr "$name.zip" "$name")
  else
    tar -C dist -czf "dist/$name.tar.gz" "$name"
  fi
done
cd dist && sha256sum ./*.tar.gz ./*.zip ./*.cdx.json | sed 's| \./| |' > SHA256SUMS
