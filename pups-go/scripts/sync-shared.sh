#!/usr/bin/env bash
# Copies what pups-go shares with the other implementations into pups/shared/ (ignored by git), where go:embed
# finds it: the owner-page assets and texts from pups-ui, and a build of webpup. Go can only embed files inside the
# module, so they are copied, not referenced. Run by `go generate ./...` before `go build`.
set -euo pipefail
cd "$(dirname "$0")/.."
ui=../lib/pups-ui
wp=../webpup
[ -f "$ui/texts.json" ] || { echo "pups-ui not found in ../lib/pups-ui" >&2; exit 1; }
[ -f "$wp/package.json" ] || { echo "webpup not found in ../webpup" >&2; exit 1; }
if [ "${SKIP_WEBPUP_BUILD:-}" = "" ]; then
  # webpup's build needs bigwide-net/lib next to the PUPS repository (webpup/tsconfig.json: @lib/*), and its npm packages.
  [ -d ../../lib/follow ] || { echo "webpup needs bigwide-net/lib next to the PUPS repository: git clone https://github.com/bigwide-net/lib.git $(cd ../.. && pwd)/lib" >&2; exit 1; }
  # Both have npm packages: webpup its build tools, lib what it bundles (e.g. dompurify).
  for d in "$wp" ../../lib; do
    [ -d "$d/node_modules" ] || (cd "$d" && npm ci --silent --no-audit --no-fund)
  done
fi
rm -rf pups/shared
mkdir -p pups/shared/assets
cp "$ui/public/pups/assets/owner.css" "$ui/public/pups/assets/owner.js" "$ui/public/pups/assets/sun.svg" pups/shared/assets/
cp "$ui/texts.json" pups/shared/texts.json
if [ "${SKIP_WEBPUP_BUILD:-}" = "" ]; then (cd "$wp" && npm run build --silent); fi
cp -R "$wp/dist" pups/shared/webpup
echo "Copied the pups-ui assets and webpup ($(find pups/shared/webpup -type f | wc -l | tr -d ' ') files) into pups/shared/."
