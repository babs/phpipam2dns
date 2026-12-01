#!/usr/bin/env bash
set -euo pipefail

MODULE=$(grep module go.mod | cut -d\  -f2)
readonly MODULE
readonly BINBASE=${MODULE##*/}
readonly VERSION=${VERSION:-${GITHUB_REF_NAME:-dev}}
COMMIT_HASH="$(git rev-parse --short HEAD)"
readonly COMMIT_HASH
BUILD_TIMESTAMP=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
readonly BUILD_TIMESTAMP
BUILDER=$(go version)
readonly BUILDER

[[ -d dist ]] && rm -rf dist
mkdir dist

# For version in sub module
# "-X '${MODULE}/main.Version=${VERSION}'"

LDFLAGS=(
  "-X 'main.Version=${VERSION}'"
  "-X 'main.CommitHash=${COMMIT_HASH}'"
  "-X 'main.BuildTimestamp=${BUILD_TIMESTAMP}'"
  "-X 'main.Builder=${BUILDER}'"
)

echo "[*] go get"
go get .

echo "[*] go builds:"
for DIST in {linux,openbsd,windows,freebsd}/{amd64,arm,arm64}; do
  # windows/arm (32-bit) is no longer a Go port.
  [[ "$DIST" == "windows/arm" ]] && continue
  GOOS=${DIST%/*}
  GOARCH=${DIST#*/}
  echo "[+]   $DIST:"
  echo "[-]    - build"
  SUFFIX=""
  [[ "$GOOS" == "windows" ]] && SUFFIX=".exe"
  TARGET=${BINBASE}-${GOOS}-${GOARCH}
  env GOOS="$GOOS" GOARCH="$GOARCH" go build -ldflags="${LDFLAGS[*]}" -o "dist/${TARGET}${SUFFIX}"
  echo "[-]    - compress"
  if [[ "$GOOS" == "windows" ]]; then
    (cd dist && zip -qm9 "${TARGET}.zip" "${TARGET}${SUFFIX}")
  else
    xz "dist/${TARGET}"
  fi
done

echo "[*] sha256sum"
(cd dist && sha256sum -- *) | tee "${BINBASE}.sha256sum"
mv "${BINBASE}.sha256sum" dist/

echo "[*] done"
