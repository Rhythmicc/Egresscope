#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CORE_GO_DIR="${ROOT_DIR}/core"
JNILIBS_DIR="${ROOT_DIR}/app/src/main/jniLibs"
ASSETS_DIR="${ROOT_DIR}/app/src/main/assets"

ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
NDK_VERSION="${NDK_VERSION:-27.2.12479018}"
NDK_DIR="${ANDROID_NDK_HOME:-${ANDROID_HOME}/ndk/${NDK_VERSION}}"

if [[ ! -d "${NDK_DIR}" ]]; then
  # Pick the latest installed NDK directory if exact version isn't present.
  NDK_DIR="$(find "${ANDROID_HOME}/ndk" -maxdepth 1 -mindepth 1 -type d 2>/dev/null | sort -V | tail -n 1 || true)"
fi
if [[ -z "${NDK_DIR}" ]] || [[ ! -d "${NDK_DIR}" ]]; then
  echo "ERROR: Android NDK not found under ${ANDROID_HOME}/ndk" >&2
  exit 1
fi

HOST_TAG="$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m)"
TOOLCHAIN_BIN="${NDK_DIR}/toolchains/llvm/prebuilt/${HOST_TAG}/bin"
if [[ ! -d "${TOOLCHAIN_BIN}" ]]; then
  # NDK prebuilts on Apple Silicon macOS live under darwin-x86_64
  TOOLCHAIN_BIN="$(find "${NDK_DIR}/toolchains/llvm/prebuilt" -maxdepth 2 -name bin -type d | head -n 1)"
fi
if [[ ! -d "${TOOLCHAIN_BIN}" ]]; then
  echo "ERROR: NDK LLVM toolchain bin not found in ${NDK_DIR}" >&2
  exit 1
fi

echo "Using Android NDK toolchain: ${TOOLCHAIN_BIN}"
mkdir -p "${JNILIBS_DIR}/arm64-v8a" "${JNILIBS_DIR}/x86_64" "${ASSETS_DIR}"

LDFLAGS="-s -w -X github.com/metacubex/tailscale/version.shortStamp=1.102.3 -X github.com/metacubex/tailscale/version.longStamp=1.102.3-tff0ecd818 -X github.com/metacubex/tailscale/version.gitCommitStamp=ff0ecd818181 -extldflags '-Wl,-z,max-page-size=16384'"

build_abi() {
  local abi="$1"
  local goarch="$2"
  local cc_bin="$3"
  local out_so="${JNILIBS_DIR}/${abi}/libegresscope.so"
  echo "Building libegresscope.so for ${abi} (GOARCH=${goarch})..."
  (
    cd "${CORE_GO_DIR}"
    CGO_ENABLED=1 \
    GOOS=android \
    GOARCH="${goarch}" \
    CC="${TOOLCHAIN_BIN}/${cc_bin}" \
    CGO_CFLAGS="-O2" \
    go build -buildmode=c-shared -tags "with_gvisor,cmfa" -trimpath -ldflags="${LDFLAGS}" -o "${out_so}" .
  )
  rm -f "${JNILIBS_DIR}/${abi}/libegresscope.h"
  file "${out_so}"
  ls -lh "${out_so}"
}

ABIS="${ANDROID_ABIS:-arm64-v8a x86_64}"
for abi in ${ABIS}; do
  case "${abi}" in
    arm64-v8a)
      build_abi "arm64-v8a" "arm64" "aarch64-linux-android24-clang"
      ;;
    x86_64)
      build_abi "x86_64" "amd64" "x86_64-linux-android24-clang"
      ;;
    *)
      echo "Unsupported ABI: ${abi}" >&2
      exit 1
      ;;
  esac
done

# Ensure geoip.metadb is bundled into Android assets
GEOIP_DST="${ASSETS_DIR}/geoip.metadb"
MAC_GEOIP="${ROOT_DIR}/../macos/build/core/geoip.metadb"
if [[ ! -s "${GEOIP_DST}" ]]; then
  if [[ -s "${MAC_GEOIP}" ]]; then
    echo "Copying cached geoip.metadb from macOS build cache..."
    cp "${MAC_GEOIP}" "${GEOIP_DST}"
  else
    echo "Downloading geoip.metadb..."
    curl -fsSL --retry 3 --connect-timeout 15 -o "${GEOIP_DST}" \
      "https://github.com/MetaCubeX/meta-rules-dat/releases/latest/download/geoip.metadb"
  fi
fi
ls -lh "${GEOIP_DST}"
echo "Android Go core build complete."
