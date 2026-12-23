#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
IOS_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
CORE_DIR="${IOS_DIR}/core"
BUILD_DIR="${IOS_DIR}/build"
XCFRAMEWORK_PATH="${BUILD_DIR}/EgresscopeCore.xcframework"
GEOIP_PATH="${BUILD_DIR}/geoip.metadb"
IOS_MIN_VERSION="${IOS_MIN_VERSION:-16.0}"
INCLUDE_SIMULATOR="${INCLUDE_SIMULATOR:-0}"

GO_LDFLAGS="-s -w -X github.com/metacubex/mihomo/constant.Version=v1.19.34 -X github.com/metacubex/tailscale/version.shortStamp=1.102.3 -X github.com/metacubex/tailscale/version.longStamp=1.102.3-tff0ecd818 -X github.com/metacubex/tailscale/version.gitCommitStamp=ff0ecd818181"

mkdir -p "${BUILD_DIR}"

# 1. Ensure geoip.metadb is available for bundling into Egresscope.app.
if [[ ! -s "${GEOIP_PATH}" ]]; then
  MACOS_GEOIP="${IOS_DIR}/../macos/build/geoip.metadb"
  if [[ -s "${MACOS_GEOIP}" ]]; then
    echo "Copying cached geoip.metadb from clients/macos/build..."
    cp "${MACOS_GEOIP}" "${GEOIP_PATH}"
  else
    echo "Downloading geoip.metadb from MetaCubeX..."
    curl -fsSL -o "${GEOIP_PATH}.tmp" \
      "https://github.com/MetaCubeX/meta-rules-dat/releases/latest/download/geoip.metadb"
    mv "${GEOIP_PATH}.tmp" "${GEOIP_PATH}"
  fi
fi

build_slice() {
  local sdk="$1"
  local arch="$2"
  local out_dir="$3"
  local min_flag="$4"

  local sdk_path
  sdk_path="$(xcrun --sdk "${sdk}" --show-sdk-path)"
  local clang_bin
  clang_bin="$(xcrun --sdk "${sdk}" --find clang)"

  rm -rf "${out_dir}"
  mkdir -p "${out_dir}/headers"

  echo "Building EgresscopeCore (${sdk} / ${arch})..."
  (
    cd "${CORE_DIR}"
    CGO_ENABLED=1 \
    GOOS=ios \
    GOARCH="${arch}" \
    CC="${clang_bin} -isysroot ${sdk_path} -arch ${arch} ${min_flag}" \
    CGO_CFLAGS="-isysroot ${sdk_path} -arch ${arch} ${min_flag}" \
    CGO_LDFLAGS="-isysroot ${sdk_path} -arch ${arch} ${min_flag}" \
    go build \
      -buildmode=c-archive \
      -trimpath \
      -tags "with_gvisor" \
      -ldflags="${GO_LDFLAGS}" \
      -o "${out_dir}/libegresscopecore.a" \
      .
  )

  mv "${out_dir}/libegresscopecore.h" "${out_dir}/headers/libegresscopecore.h"
  cat > "${out_dir}/headers/module.modulemap" <<'EOF'
module EgresscopeCore {
    header "libegresscopecore.h"
    export *
}
EOF
}

IOS_SLICE_DIR="${BUILD_DIR}/ios-arm64"
build_slice "iphoneos" "arm64" "${IOS_SLICE_DIR}" "-miphoneos-version-min=${IOS_MIN_VERSION}"

XC_ARGS=(
  -library "${IOS_SLICE_DIR}/libegresscopecore.a"
  -headers "${IOS_SLICE_DIR}/headers"
)

if [[ "${INCLUDE_SIMULATOR}" == "1" ]]; then
  SIM_SLICE_DIR="${BUILD_DIR}/ios-sim-arm64"
  build_slice "iphonesimulator" "arm64" "${SIM_SLICE_DIR}" "-mios-simulator-version-min=${IOS_MIN_VERSION}"
  XC_ARGS+=(
    -library "${SIM_SLICE_DIR}/libegresscopecore.a"
    -headers "${SIM_SLICE_DIR}/headers"
  )
fi

rm -rf "${XCFRAMEWORK_PATH}"
xcodebuild -create-xcframework "${XC_ARGS[@]}" -output "${XCFRAMEWORK_PATH}"
echo "Built ${XCFRAMEWORK_PATH}"
