#!/bin/bash
set -e

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$DIR"

NEW_VERSION="${1#v}"
if [ -z "$NEW_VERSION" ]; then
  echo "Usage: $0 <semver>  (example: $0 0.2.0)" >&2
  exit 1
fi

if ! [[ "$NEW_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "Error: '$NEW_VERSION' is not a valid SemVer string (expected X.Y.Z or X.Y.Z-prerelease)." >&2
  exit 1
fi

printf '%s\n' "$NEW_VERSION" > VERSION

if [ -f "web/package.json" ]; then
  node -e '
    const fs = require("fs");
    const p = "web/package.json";
    const pkg = JSON.parse(fs.readFileSync(p, "utf8"));
    pkg.version = process.argv[1];
    fs.writeFileSync(p, JSON.stringify(pkg, null, 2) + "\n");
  ' "$NEW_VERSION"
fi

echo "Updated VERSION and web/package.json to ${NEW_VERSION}."
echo ""
echo "Next steps to publish a release:"
echo "  git add VERSION web/package.json"
echo "  git commit -m \"chore(release): v${NEW_VERSION}\""
echo "  git tag -a v${NEW_VERSION} -m \"Release v${NEW_VERSION}\""
echo "  git push origin main --follow-tags"
