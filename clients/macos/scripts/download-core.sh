#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CORE_DIR="${CORE_DIR:-${ROOT_DIR}/build/core}"
MIHOMO_VERSION="${MIHOMO_VERSION:-v1.19.34}"
DOWNLOAD_MIHOMO_BIN="${DOWNLOAD_MIHOMO_BIN:-0}"

RAW_ARCH="${TARGET_ARCH:-universal}"
case "${RAW_ARCH}" in
  universal|all)
    TARGET_ARCH="universal"
    ;;
  arm64|aarch64)
    TARGET_ARCH="arm64"
    ;;
  x86_64|amd64)
    TARGET_ARCH="x86_64"
    ;;
  *)
    echo "Unsupported TARGET_ARCH: ${RAW_ARCH} (expected: universal, arm64, x86_64)" >&2
    exit 1
    ;;
esac

mkdir -p "${CORE_DIR}"

GEOIP_DB="${CORE_DIR}/geoip.metadb"
GEOIP_URL="https://github.com/MetaCubeX/meta-rules-dat/releases/latest/download/geoip.metadb"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

if [[ ! -s "${GEOIP_DB}" ]]; then
  echo "Downloading geoip.metadb..."
  curl -fsSL --retry 3 --connect-timeout 15 -o "${TMP_DIR}/geoip.metadb" "${GEOIP_URL}"
  mv "${TMP_DIR}/geoip.metadb" "${GEOIP_DB}"
else
  echo "geoip.metadb already cached at ${GEOIP_DB}"
fi

if [[ "${DOWNLOAD_MIHOMO_BIN}" == "1" ]]; then
  MIHOMO_BIN="${CORE_DIR}/mihomo"
  VERSION_STAMP="${CORE_DIR}/.mihomo-version"

  download_mihomo_slice() {
    local slice_arch="$1"
    local release_arch="$2"
    local dest_bin="${CORE_DIR}/mihomo-${slice_arch}"
    local stamp_file="${CORE_DIR}/.mihomo-${slice_arch}-version"
    local expected_stamp="${MIHOMO_VERSION}-${release_arch}"
    local url="https://github.com/MetaCubeX/mihomo/releases/download/${MIHOMO_VERSION}/mihomo-${release_arch}-${MIHOMO_VERSION}.gz"

    if [[ ! -x "${dest_bin}" ]] || [[ ! -f "${stamp_file}" ]] || [[ "$(cat "${stamp_file}")" != "${expected_stamp}" ]]; then
      echo "Downloading mihomo ${MIHOMO_VERSION} (${release_arch})..."
      curl -fsSL --retry 3 --connect-timeout 15 -o "${TMP_DIR}/mihomo-${slice_arch}.gz" "${url}"
      gzip -dc "${TMP_DIR}/mihomo-${slice_arch}.gz" > "${TMP_DIR}/mihomo-${slice_arch}"
      chmod 0755 "${TMP_DIR}/mihomo-${slice_arch}"
      mv "${TMP_DIR}/mihomo-${slice_arch}" "${dest_bin}"
      printf '%s' "${expected_stamp}" > "${stamp_file}"
    fi
  }

  EXPECTED_MAIN_STAMP="${MIHOMO_VERSION}-${TARGET_ARCH}"
  case "${TARGET_ARCH}" in
    universal)
      download_mihomo_slice "arm64" "darwin-arm64"
      download_mihomo_slice "x86_64" "darwin-amd64-compatible"
      lipo -create "${CORE_DIR}/mihomo-arm64" "${CORE_DIR}/mihomo-x86_64" -output "${TMP_DIR}/mihomo-universal"
      chmod 0755 "${TMP_DIR}/mihomo-universal"
      mv "${TMP_DIR}/mihomo-universal" "${MIHOMO_BIN}"
      printf '%s' "${EXPECTED_MAIN_STAMP}" > "${VERSION_STAMP}"
      ;;
    arm64)
      download_mihomo_slice "arm64" "darwin-arm64"
      install -m 0755 "${CORE_DIR}/mihomo-arm64" "${MIHOMO_BIN}"
      printf '%s' "${EXPECTED_MAIN_STAMP}" > "${VERSION_STAMP}"
      ;;
    x86_64)
      download_mihomo_slice "x86_64" "darwin-amd64-compatible"
      install -m 0755 "${CORE_DIR}/mihomo-x86_64" "${MIHOMO_BIN}"
      printf '%s' "${EXPECTED_MAIN_STAMP}" > "${VERSION_STAMP}"
      ;;
  esac
  chmod 0755 "${MIHOMO_BIN}"
fi

echo "Core assets ready (embedded Mihomo ${MIHOMO_VERSION} is compiled into egresscoped):"
ls -lh "${GEOIP_DB}"
