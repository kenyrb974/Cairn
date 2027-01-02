#!/usr/bin/env bash
# Builds what a release publishes, in dist/: one archive and one list of
# components (CycloneDX) per platform, and SHA256SUMS. Publishes nothing.
#   .github/build-release.sh v0.1.0
# Two builds of one commit give the same files, byte for byte, with the same
# version of Go: that is how anyone can check what was published
# (docs/INSTALL.md). Nothing here may depend on the machine or on the hour.
set -euo pipefail
version=${1:?version, for example v0.1.0}
cd "$(dirname "$0")/.."
unset GOFLAGS GOEXPERIMENT GOAMD64 GOARM64 GOFIPS140
export LC_ALL=C TZ=UTC
GOTOOLCHAIN=$(sed -n 's/^toolchain //p' go.mod) # even with a newer Go installed
export GOTOOLCHAIN=${GOTOOLCHAIN:?no toolchain in go.mod}
# The hour of the commit stands for the hour of the build.
epoch=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}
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
  "$tools/cyclonedx-gomod" bin -json -std -licenses -noserial -version "$version" -output "$tools/sbom.json" "dist/$name/$bin"
  # These two licenses are looked up on the network, and not always found.
  jq --argjson at "$epoch" 'def license($id): .evidence.licenses = [{license: {id: $id}}];
    .metadata.timestamp = ($at | todate) | .metadata.component |= license("Apache-2.0")
    | (.components[] | select(.name == "std")) |= license("BSD-3-Clause")' "$tools/sbom.json" > "dist/$name.cdx.json"
  cp LICENSE NOTICE THIRD-PARTY-LICENSES README.md README.en.md cairn.example.json finance.example.json tasks.example.json "dist/$name/"
  cp -r deploy "dist/$name/deploy"
  chmod -R u=rwX,go=rX "dist/$name"
  find "dist/$name" -exec touch -h -d "@$epoch" {} +
  if [ "$os" = windows ]; then
    (cd dist && find "$name" | sort | zip -qX "$name.zip" -@)
  else
    tar -C dist --format=gnu --sort=name --owner=0 --group=0 --numeric-owner -cf - "$name" | gzip -9n > "dist/$name.tar.gz"
  fi
done
cd dist && sha256sum ./*.tar.gz ./*.zip ./*.cdx.json | sed 's| \./| |' > SHA256SUMS
