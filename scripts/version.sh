#!/bin/bash
# Shared version resolver for Lapwing local builds, packaging scripts, and CI.
# Resolution order:
#   1. Explicit VERSION env var (e.g., CI tag release)
#   2. Exact semver Git tag on HEAD (vX.Y.Z or vX.Y.Z-prerelease) -> clean release version
#   3. Root VERSION file -> "<base>-dev" for non-tag commits (never falls back to a raw commit hash)

_LAPWING_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

_read_base_version() {
  if [ -f "${_LAPWING_ROOT}/VERSION" ]; then
    tr -d '[:space:]' < "${_LAPWING_ROOT}/VERSION" | sed 's/^v//'
  else
    echo "0.1.0"
  fi
}

_resolve_version() {
  if [ -n "${VERSION:-}" ]; then
    echo "${VERSION#v}"
    return
  fi

  local exact_tag
  exact_tag="$(git -C "${_LAPWING_ROOT}" describe --tags --exact-match 2>/dev/null || true)"
  if [[ "$exact_tag" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$ ]]; then
    echo "${exact_tag#v}"
    return
  fi

  local base
  base="$(_read_base_version)"
  if [ -z "$base" ]; then
    base="0.1.0"
  fi
  echo "${base}-dev"
}

_resolve_release_repo() {
  if [ -n "${RELEASE_REPO:-}" ]; then
    echo "${RELEASE_REPO}"
    return
  fi
  if [ -n "${GITHUB_REPOSITORY:-}" ]; then
    echo "${GITHUB_REPOSITORY}"
    return
  fi
  echo "open-free-llm-api/lapwing"
}

VERSION="$(_resolve_version)"
# Apple CFBundleShortVersionString requires numeric X.Y.Z without prerelease suffix.
SHORT_VERSION="$(echo "${VERSION}" | sed -E 's/^([0-9]+\.[0-9]+\.[0-9]+).*/\1/')"
if ! [[ "${SHORT_VERSION}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  SHORT_VERSION="0.1.0"
fi
BUNDLE_BUILD="${BUNDLE_BUILD:-$(git -C "${_LAPWING_ROOT}" rev-list --count HEAD 2>/dev/null || echo "1")}"
COMMIT="${COMMIT:-$(git -C "${_LAPWING_ROOT}" rev-parse --short HEAD 2>/dev/null || echo "none")}"
BUILD_TIME="${BUILD_TIME:-$(date -u +"%Y-%m-%dT%H:%M:%SZ")}"
RELEASE_REPO="$(_resolve_release_repo)"
if [ "${TELEMETRY_ENDPOINT+set}" = "set" ]; then
  TELEMETRY_ENDPOINT="${TELEMETRY_ENDPOINT}"
else
  TELEMETRY_ENDPOINT="${LAPWING_TELEMETRY_ENDPOINT-https://telemetry.freellm.net}"
fi

_PKG="github.com/open-free-llm-api/lapwing/internal/server"
_TELEMETRY_PKG="github.com/open-free-llm-api/lapwing/internal/telemetry"
LAPWING_LDFLAGS="-s -w -X ${_PKG}.Version=${VERSION} -X ${_PKG}.Commit=${COMMIT} -X ${_PKG}.BuildTime=${BUILD_TIME} -X ${_PKG}.ReleaseRepo=${RELEASE_REPO}"
if [ -n "${UPDATE_FEED_URL:-}" ]; then
  LAPWING_LDFLAGS="${LAPWING_LDFLAGS} -X ${_PKG}.UpdateFeedURL=${UPDATE_FEED_URL}"
fi
if [ -n "${TELEMETRY_ENDPOINT:-}" ]; then
  LAPWING_LDFLAGS="${LAPWING_LDFLAGS} -X ${_TELEMETRY_PKG}.DefaultEndpoint=${TELEMETRY_ENDPOINT}"
fi

# When executed directly (e.g., from Makefile), print requested field or summary.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  case "${1:-version}" in
    version)            echo "${VERSION}" ;;
    short-version)      echo "${SHORT_VERSION}" ;;
    bundle-build)       echo "${BUNDLE_BUILD}" ;;
    commit)             echo "${COMMIT}" ;;
    build-time)         echo "${BUILD_TIME}" ;;
    release-repo)       echo "${RELEASE_REPO}" ;;
    telemetry-endpoint) echo "${TELEMETRY_ENDPOINT}" ;;
    ldflags)            echo "${LAPWING_LDFLAGS}" ;;
    *)
      echo "Usage: $0 {version|short-version|bundle-build|commit|build-time|release-repo|telemetry-endpoint|ldflags}" >&2
      exit 1
      ;;
  esac
fi
