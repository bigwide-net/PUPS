#!/usr/bin/env bash
# Builds the files of a GitHub release into dist/: pups-php.zip, pups-go for each platform and SHA256SUMS.
# Usage: scripts/build-release.sh [v0.1.0]      (with a tag: it must match VERSION in pups-php and pups-go)
# Needs zip, Go, Node.js and bigwide-net/lib next to this repository. .github/workflows/release.yml runs it.
set -euo pipefail
cd "$(dirname "$0")/.."

php=$(sed -nE "s/^const VERSION = '(.*)';.*/\1/p" pups-php/pups/lib/config.php)
go=$(sed -nE 's/^const VERSION = "(.*)".*/\1/p' pups-go/pups/config.go)
[ -n "$php" ] && [ "$php" = "$go" ] || { echo "VERSION differs: pups-php '$php', pups-go '$go'" >&2; exit 1; }
[ "${1:-v$php}" = "v$php" ] || { echo "The tag $1 doesn't match VERSION $php" >&2; exit 1; }

(cd pups-go && go generate ./...)
# pups-php comes with a committed build of webpup. It must be the one that pups-go embeds.
diff -r pups-go/pups/shared/webpup pups-php/pups/webpup >/dev/null ||
  { echo "pups-php/pups/webpup is out of date: run pups-php/scripts/sync-webpup.sh and commit it" >&2; exit 1; }

rm -rf dist
mkdir dist
pups-php/scripts/make-zip.sh
mv pups-php/pups-php.zip dist/
node scripts/third-party-licenses.mjs > dist/THIRD-PARTY-LICENSES
(cd dist && zip -X -q pups-php.zip THIRD-PARTY-LICENSES && rm THIRD-PARTY-LICENSES)

export COPYFILE_DISABLE=1   # no ._ files in archives made on macOS
for p in linux/amd64 linux/arm64 darwin/arm64; do
  name=pups-go-${p/\//-}
  mkdir "dist/$name"
  (cd pups-go && CGO_ENABLED=0 GOOS=${p%/*} GOARCH=${p#*/} go build -trimpath -ldflags='-s -w' -o "../dist/$name/pups-go" ./cmd/pups-go)
  cp pups-go/config.example.json pups-go/README.md LICENSE "dist/$name/"
  node scripts/third-party-licenses.mjs "$p" > "dist/$name/THIRD-PARTY-LICENSES"
  tar -C dist -czf "dist/$name.tar.gz" "$name"
  rm -r "dist/$name"
done

cd dist
if command -v sha256sum >/dev/null; then sha256sum *.zip *.tar.gz; else shasum -a 256 *.zip *.tar.gz; fi > SHA256SUMS
echo "Built PUPS $php in dist/:"
cat SHA256SUMS
