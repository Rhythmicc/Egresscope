#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPO_ROOT="$(cd "${ROOT_DIR}/../.." && pwd)"
MACOSX_MIN_VERSION="${MACOSX_MIN_VERSION:-14.0}"

CORE_CHANNEL="${CORE_CHANNEL:-stable}"
case "${CORE_CHANNEL}" in
  stable|alpha)
    ;;
  *)
    echo "Unsupported CORE_CHANNEL: ${CORE_CHANNEL} (expected: stable or alpha)" >&2
    exit 1
    ;;
esac

RAW_ARCH="${TARGET_ARCH:-both}"
case "${RAW_ARCH}" in
  both|all)
    ARCH_LIST=(arm64 x86_64)
    ;;
  arm64|aarch64)
    ARCH_LIST=(arm64)
    ;;
  x86_64|amd64)
    ARCH_LIST=(x86_64)
    ;;
  *)
    echo "Unsupported TARGET_ARCH: ${RAW_ARCH} (expected: both, arm64, x86_64)" >&2
    exit 1
    ;;
esac

REPO_VERSION_FILE="${REPO_ROOT}/APP_VERSION"
DEFAULT_APP_VERSION="0.2.3"
if [[ -f "${REPO_VERSION_FILE}" ]]; then
  DEFAULT_APP_VERSION="$(tr -d '[:space:]' < "${REPO_VERSION_FILE}")"
fi
APP_VERSION="${APP_VERSION:-${DEFAULT_APP_VERSION}}"
CORE_BUILD="${CORE_BUILD:-$(($(date -u +%s) / 10))}"
MIHOMO_REF="${MIHOMO_REF:-}"
MIHOMO_VERSION_LABEL="${MIHOMO_VERSION_LABEL:-}"
RELEASE_REPO="${RELEASE_REPO:-Rhythmicc/Egresscope}"
RELEASE_TAG="core-channel-${CORE_CHANNEL}"
OUT_DIR="${OUT_DIR:-${ROOT_DIR}/dist/core-${CORE_CHANNEL}}"
SKIP_TESTS="${SKIP_TESTS:-0}"
PUBLISHED_AT="${PUBLISHED_AT:-$(date -u +"%Y-%m-%dT%H:%M:%SZ")}"

WORK_TMP="$(mktemp -d /tmp/egresscope-core-build.XXXXXX)"
cleanup() {
  rm -rf "${WORK_TMP}"
}
trap cleanup EXIT

echo "Staging isolated Go workspace in ${WORK_TMP}..."
mkdir -p "${WORK_TMP}/clients/macos"
cp -R "${REPO_ROOT}/clients/core" "${WORK_TMP}/clients/core"
cp -R "${REPO_ROOT}/clients/macos/daemon" "${WORK_TMP}/clients/macos/daemon"

STAGE_CORE="${WORK_TMP}/clients/core"
STAGE_DAEMON="${WORK_TMP}/clients/macos/daemon"

if [[ -n "${MIHOMO_REF}" ]]; then
  echo "Updating staged modules to github.com/metacubex/mihomo@${MIHOMO_REF}..."
  (
    cd "${STAGE_CORE}"
    GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}" go get "github.com/metacubex/mihomo@${MIHOMO_REF}"
    go mod tidy
  )
  (
    cd "${STAGE_DAEMON}"
    GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}" go get "github.com/metacubex/mihomo@${MIHOMO_REF}"
    go mod tidy
  )
fi

if [[ "${SKIP_TESTS}" != "1" ]]; then
  echo "Running compatibility Go tests against target Mihomo version..."
  (cd "${STAGE_CORE}" && go test -tags "with_gvisor" ./...)
  (cd "${STAGE_DAEMON}" && go test -tags "with_gvisor" ./...)
fi

RESOLVED_MOD_VER="$(cd "${STAGE_DAEMON}" && go list -m -f '{{.Version}}' github.com/metacubex/mihomo)"
if [[ -z "${MIHOMO_VERSION_LABEL}" ]]; then
  MIHOMO_VERSION_LABEL="${RESOLVED_MOD_VER}"
fi

SAFE_VER_SLUG="$(printf '%s' "${MIHOMO_VERSION_LABEL}" | tr -cs 'A-Za-z0-9._-' '-')"
SAFE_VER_SLUG="${SAFE_VER_SLUG#-}"
SAFE_VER_SLUG="${SAFE_VER_SLUG%-}"

DAEMON_VERSION="${APP_VERSION}-${CORE_BUILD}"
DAEMON_LDFLAGS="-s -w -X github.com/Rhythmicc/Egresscope/clients/core/service.DaemonVersion=${DAEMON_VERSION} -X github.com/metacubex/mihomo/constant.Version=${MIHOMO_VERSION_LABEL} -X github.com/metacubex/tailscale/version.shortStamp=1.102.3 -X github.com/metacubex/tailscale/version.longStamp=1.102.3-tff0ecd818 -X github.com/metacubex/tailscale/version.gitCommitStamp=ff0ecd818181"

rm -rf "${OUT_DIR}"
mkdir -p "${OUT_DIR}"

MANIFEST_ENTRIES_FILE="${WORK_TMP}/assets.tsv"
: > "${MANIFEST_ENTRIES_FILE}"

build_and_package_arch() {
  local arch="$1"
  local goarch clang_arch
  case "${arch}" in
    arm64)
      goarch="arm64"
      clang_arch="arm64"
      ;;
    x86_64)
      goarch="amd64"
      clang_arch="x86_64"
      ;;
    *)
      echo "Internal error: unexpected arch ${arch}" >&2
      exit 1
      ;;
  esac

  local pkg_dir="${WORK_TMP}/pkg-${arch}"
  mkdir -p "${pkg_dir}"
  local bin_path="${pkg_dir}/egresscoped"
  local sig_path="${pkg_dir}/egresscoped.sig"
  local pub_path="${pkg_dir}/egresscoped.pub"
  local meta_path="${pkg_dir}/core-metadata.json"

  echo "Building signed egresscoped (${arch}, Mihomo=${MIHOMO_VERSION_LABEL}, build=${CORE_BUILD})..."
  (
    cd "${STAGE_DAEMON}"
    MACOSX_DEPLOYMENT_TARGET="${MACOSX_MIN_VERSION}" \
    CGO_ENABLED=1 \
    GOOS=darwin \
    GOARCH="${goarch}" \
    GOAMD64=v1 \
    CC="xcrun clang -arch ${clang_arch}" \
    CGO_CFLAGS="-arch ${clang_arch} -mmacosx-version-min=${MACOSX_MIN_VERSION}" \
    CGO_LDFLAGS="-arch ${clang_arch} -mmacosx-version-min=${MACOSX_MIN_VERSION}" \
    go build -trimpath -tags "with_gvisor" -ldflags="${DAEMON_LDFLAGS}" -o "${bin_path}" ./cmd/egresscoped
  )

  xattr -c "${bin_path}" 2>/dev/null || true
  codesign --force --sign - "${bin_path}"

  (
    cd "${STAGE_DAEMON}"
    go run ./cmd/egresscope-sign \
      -bin "${bin_path}" \
      -build "${CORE_BUILD}" \
      -sig-out "${sig_path}" \
      -pub-out "${pub_path}"
    go run ./cmd/egresscope-sign \
      -verify \
      -bin "${bin_path}" \
      -sig "${sig_path}" \
      -pub "${pub_path}"
  )

  local arch_info
  arch_info="$(lipo -info "${bin_path}")"
  echo "  ${arch_info}"
  if [[ "${arch_info}" != *"${arch}"* ]]; then
    echo "ERROR: expected ${arch} slice in ${bin_path}, got: ${arch_info}" >&2
    exit 1
  fi

  python3 - "${meta_path}" "${CORE_CHANNEL}" "${MIHOMO_VERSION_LABEL}" "${MIHOMO_REF:-${RESOLVED_MOD_VER}}" "${RESOLVED_MOD_VER}" "${DAEMON_VERSION}" "${CORE_BUILD}" "${arch}" "${PUBLISHED_AT}" <<'PY'
import json, sys
out_path, channel, mihomo_ver, mihomo_ref, go_mod_ver, daemon_ver, build_no, arch, pub_at = sys.argv[1:]
with open(out_path, "w", encoding="utf-8") as f:
    json.dump({
        "channel": channel,
        "mihomoVersion": mihomo_ver,
        "mihomoRef": mihomo_ref,
        "goModuleVersion": go_mod_ver,
        "daemonVersion": daemon_ver,
        "buildNumber": int(build_no),
        "arch": arch,
        "publishedAt": pub_at,
    }, f, indent=2)
    f.write("\n")
PY

  local archive_name="Egresscope-Core-${SAFE_VER_SLUG}-macos-${arch}.tar.gz"
  local archive_path="${OUT_DIR}/${archive_name}"
  COPYFILE_DISABLE=1 tar -czf "${archive_path}" -C "${pkg_dir}" \
    egresscoped egresscoped.sig egresscoped.pub core-metadata.json

  local archive_sha archive_size sig_line
  archive_sha="$(shasum -a 256 "${archive_path}" | awk '{print $1}')"
  archive_size="$(stat -f%z "${archive_path}")"
  sig_line="$(tr -d '\r\n' < "${sig_path}")"
  printf '%s\t%s\t%s\t%s\t%s\n' "${arch}" "${archive_name}" "${archive_size}" "${archive_sha}" "${sig_line}" >> "${MANIFEST_ENTRIES_FILE}"
}

for arch in "${ARCH_LIST[@]}"; do
  build_and_package_arch "${arch}"
done

python3 - \
  "${OUT_DIR}/core-manifest.json" \
  "${MANIFEST_ENTRIES_FILE}" \
  "${CORE_CHANNEL}" \
  "${MIHOMO_VERSION_LABEL}" \
  "${MIHOMO_REF:-${RESOLVED_MOD_VER}}" \
  "${RESOLVED_MOD_VER}" \
  "${DAEMON_VERSION}" \
  "${CORE_BUILD}" \
  "${PUBLISHED_AT}" \
  "${RELEASE_REPO}" \
  "${RELEASE_TAG}" <<'PY'
import json, sys

(
    manifest_path,
    entries_path,
    channel,
    mihomo_ver,
    mihomo_ref,
    go_mod_ver,
    daemon_ver,
    build_no,
    pub_at,
    repo,
    tag,
) = sys.argv[1:]

assets = {}
with open(entries_path, "r", encoding="utf-8") as f:
    for line in f:
        line = line.rstrip("\n")
        if not line:
            continue
        arch, name, size, sha256, sig = line.split("\t")
        assets[arch] = {
            "name": name,
            "downloadUrl": f"https://github.com/{repo}/releases/download/{tag}/{name}",
            "size": int(size),
            "sha256": sha256,
            "sig": sig,
        }

manifest = {
    "channel": channel,
    "mihomoVersion": mihomo_ver,
    "mihomoRef": mihomo_ref,
    "goModuleVersion": go_mod_ver,
    "daemonVersion": daemon_ver,
    "buildNumber": int(build_no),
    "publishedAt": pub_at,
    "htmlUrl": f"https://github.com/{repo}/releases/tag/{tag}",
    "assets": assets,
}

with open(manifest_path, "w", encoding="utf-8") as f:
    json.dump(manifest, f, indent=2)
    f.write("\n")
PY

(
  cd "${OUT_DIR}"
  shasum -a 256 Egresscope-Core-*.tar.gz core-manifest.json > SHA256SUMS.txt
)

echo "Packaged Egresscope core (${CORE_CHANNEL}, Mihomo=${MIHOMO_VERSION_LABEL}, build=${CORE_BUILD}) in ${OUT_DIR}:"
ls -lh "${OUT_DIR}"
cat "${OUT_DIR}/core-manifest.json"
