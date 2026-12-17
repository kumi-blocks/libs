#!/usr/bin/env bash
set -euo pipefail

VERSION="${SWAGGER_UI_VERSION:-5.36.0}"
INTEGRITY="${SWAGGER_UI_INTEGRITY:-sha512-Lt6/Kb0gXmLdiabLhvso4VdJP9V7qJWB0zh0gzeXUV3+CMOTzMmvpJRSXN7EAjfwixwmoi9ezDbLHiexC7lA9A==}"
DEST="$(cd "$(dirname "$0")/.." && pwd)/go/apidocs/swaggerui"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

curl -fsSL -o "$tmp/pkg.tgz" "https://registry.npmjs.org/swagger-ui-dist/-/swagger-ui-dist-${VERSION}.tgz"
got="sha512-$(openssl dgst -sha512 -binary "$tmp/pkg.tgz" | openssl base64 -A)"
if [ "$got" != "$INTEGRITY" ]; then
  echo "swagger-ui-dist ${VERSION}: integrity is ${got}, expected ${INTEGRITY}" >&2
  exit 1
fi

mkdir "$tmp/pkg"
tar -xzf "$tmp/pkg.tgz" -C "$tmp/pkg"
for f in swagger-ui-bundle.js swagger-ui.css favicon-32x32.png LICENSE NOTICE; do
  cp "$tmp/pkg/package/$f" "$DEST/$f"
done
echo "$VERSION" >"$DEST/VERSION"
echo "swagger-ui-dist ${VERSION} copied to ${DEST}"
