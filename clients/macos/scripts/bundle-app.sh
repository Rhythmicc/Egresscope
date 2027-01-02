#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BUILD_DIR="${ROOT_DIR}/build"
DIST_DIR="${ROOT_DIR}/dist"
APP_BUNDLE="${DIST_DIR}/Egresscope.app"
CORE_DIR="${BUILD_DIR}/core"
MACOSX_MIN_VERSION="${MACOSX_MIN_VERSION:-14.0}"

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

mkdir -p "${BUILD_DIR}" "${DIST_DIR}"

echo "Ensuring mihomo core & geoip assets (TARGET_ARCH=${TARGET_ARCH})..."
TARGET_ARCH="${TARGET_ARCH}" CORE_DIR="${CORE_DIR}" "${ROOT_DIR}/scripts/download-core.sh"

ICON_SRC="${ROOT_DIR}/assets/AppIcon-1024.png"
if [[ ! -f "${BUILD_DIR}/AppIcon.icns" ]] || [[ ! -f "${BUILD_DIR}/AppIcon.png" ]] || [[ "${ROOT_DIR}/scripts/generate-icon.swift" -nt "${BUILD_DIR}/AppIcon.icns" ]] || [[ "${ICON_SRC}" -nt "${BUILD_DIR}/AppIcon.icns" ]]; then
  echo "Generating macOS AppIcon.icns and AppIcon.png..."
  swift "${ROOT_DIR}/scripts/generate-icon.swift" "${ICON_SRC}" "${BUILD_DIR}/AppIcon.icns" "${BUILD_DIR}/AppIcon.png"
fi

REPO_VERSION_FILE="${ROOT_DIR}/../../APP_VERSION"
DEFAULT_APP_VERSION="0.2.3"
if [[ -f "${REPO_VERSION_FILE}" ]]; then
  DEFAULT_APP_VERSION="$(tr -d '[:space:]' < "${REPO_VERSION_FILE}")"
fi
APP_VERSION="${APP_VERSION:-${DEFAULT_APP_VERSION}}"
APP_BUILD="${APP_BUILD:-$(($(date -u +%s) / 10))}"
MIHOMO_VERSION="${MIHOMO_VERSION:-$(cd "${ROOT_DIR}/daemon" && go list -m -f '{{.Version}}' github.com/metacubex/mihomo)}"

DAEMON_LDFLAGS="-s -w -X github.com/Rhythmicc/Egresscope/clients/core/service.DaemonVersion=${APP_VERSION}-${APP_BUILD} -X github.com/metacubex/mihomo/constant.Version=${MIHOMO_VERSION} -X github.com/metacubex/tailscale/version.shortStamp=1.102.3 -X github.com/metacubex/tailscale/version.longStamp=1.102.3-tff0ecd818 -X github.com/metacubex/tailscale/version.gitCommitStamp=ff0ecd818181"

build_daemon_slice() {
  local goarch="$1"
  local clang_arch="$2"
  local out_path="$3"
  echo "  -> egresscoped (${goarch}, minos ${MACOSX_MIN_VERSION})..."
  (
    cd "${ROOT_DIR}/daemon"
    MACOSX_DEPLOYMENT_TARGET="${MACOSX_MIN_VERSION}" \
    CGO_ENABLED=1 \
    GOOS=darwin \
    GOARCH="${goarch}" \
    GOAMD64=v1 \
    CC="xcrun clang -arch ${clang_arch}" \
    CGO_CFLAGS="-arch ${clang_arch} -mmacosx-version-min=${MACOSX_MIN_VERSION}" \
    CGO_LDFLAGS="-arch ${clang_arch} -mmacosx-version-min=${MACOSX_MIN_VERSION}" \
    go build -trimpath -tags "with_gvisor" -ldflags="${DAEMON_LDFLAGS}" -o "${out_path}" ./cmd/egresscoped
  )
}

echo "Building egresscoped (Go, TARGET_ARCH=${TARGET_ARCH})..."
case "${TARGET_ARCH}" in
  universal)
    build_daemon_slice "arm64" "arm64" "${BUILD_DIR}/egresscoped-arm64"
    build_daemon_slice "amd64" "x86_64" "${BUILD_DIR}/egresscoped-x86_64"
    lipo -create "${BUILD_DIR}/egresscoped-arm64" "${BUILD_DIR}/egresscoped-x86_64" -output "${BUILD_DIR}/egresscoped"
    ;;
  arm64)
    build_daemon_slice "arm64" "arm64" "${BUILD_DIR}/egresscoped"
    ;;
  x86_64)
    build_daemon_slice "amd64" "x86_64" "${BUILD_DIR}/egresscoped"
    ;;
esac

case "${TARGET_ARCH}" in
  universal)
    SWIFT_ARCH_FLAGS=(--arch arm64 --arch x86_64)
    ;;
  arm64)
    SWIFT_ARCH_FLAGS=(--arch arm64)
    ;;
  x86_64)
    SWIFT_ARCH_FLAGS=(--arch x86_64)
    ;;
esac

echo "Building EgresscopeApp (Swift release, TARGET_ARCH=${TARGET_ARCH})..."
(
  cd "${ROOT_DIR}/app"
  swift build -c release "${SWIFT_ARCH_FLAGS[@]}"
)
SWIFT_BIN_DIR="$(cd "${ROOT_DIR}/app" && swift build -c release "${SWIFT_ARCH_FLAGS[@]}" --show-bin-path)"
SWIFT_EXE="${SWIFT_BIN_DIR}/EgresscopeApp"

if [[ ! -x "${SWIFT_EXE}" ]]; then
  echo "Missing compiled Swift executable at ${SWIFT_EXE}" >&2
  exit 1
fi

echo "Assembling ${APP_BUNDLE}..."
rm -rf "${APP_BUNDLE}"
mkdir -p "${APP_BUNDLE}/Contents/MacOS" "${APP_BUNDLE}/Contents/Resources/core"

install -m 0755 "${SWIFT_EXE}" "${APP_BUNDLE}/Contents/MacOS/EgresscopeApp"
SDK_VERSION="$(xcrun --sdk macosx --show-sdk-version)"
echo "Patching EgresscopeApp LC_BUILD_VERSION (minos ${MACOSX_MIN_VERSION}, sdk ${SDK_VERSION})..."
xcrun vtool -set-build-version macos "${MACOSX_MIN_VERSION}" "${SDK_VERSION}" -replace \
  -output "${APP_BUNDLE}/Contents/MacOS/EgresscopeApp" \
  "${APP_BUNDLE}/Contents/MacOS/EgresscopeApp"
install -m 0755 "${BUILD_DIR}/egresscoped" "${APP_BUNDLE}/Contents/MacOS/egresscoped"
install -m 0644 "${CORE_DIR}/geoip.metadb" "${APP_BUNDLE}/Contents/Resources/core/geoip.metadb"
install -m 0644 "${BUILD_DIR}/AppIcon.icns" "${APP_BUNDLE}/Contents/Resources/AppIcon.icns"
install -m 0644 "${BUILD_DIR}/AppIcon.png" "${APP_BUNDLE}/Contents/Resources/AppIcon.png"

cat > "${APP_BUNDLE}/Contents/Resources/core-info.json" <<COREINFO
{
  "mihomoVersion": "${MIHOMO_VERSION}",
  "daemonVersion": "${APP_VERSION}-${APP_BUILD}",
  "buildNumber": ${APP_BUILD}
}
COREINFO

cat > "${APP_BUNDLE}/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key>
    <string>zh_CN</string>
    <key>CFBundleDisplayName</key>
    <string>Egresscope</string>
    <key>CFBundleExecutable</key>
    <string>EgresscopeApp</string>
    <key>CFBundleIconFile</key>
    <string>AppIcon</string>
    <key>CFBundleIdentifier</key>
    <string>com.egresscope.app</string>
    <key>CFBundleInfoDictionaryVersion</key>
    <string>6.0</string>
    <key>CFBundleName</key>
    <string>Egresscope</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>${APP_VERSION}</string>
    <key>CFBundleVersion</key>
    <string>${APP_BUILD}</string>
    <key>LSMinimumSystemVersion</key>
    <string>14.0</string>
    <key>LSUIElement</key>
    <true/>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>NSLocalNetworkUsageDescription</key>
    <string>Egresscope 需要访问本地回环接口及局域网地址以管理代理内核并拉取局域网订阅。</string>
    <key>NSAppleEventsUsageDescription</key>
    <string>Egresscope 仅在安装或卸载 TUN 模式所需的 LaunchDaemon 后台服务时请求管理员授权。</string>
</dict>
</plist>
PLIST

find "${APP_BUNDLE}" -exec xattr -c {} + 2>/dev/null || true

echo "Ad-hoc signing nested binaries and bundle..."
codesign --force --sign - "${APP_BUNDLE}/Contents/MacOS/egresscoped"
codesign --force --sign - "${APP_BUNDLE}/Contents/MacOS/EgresscopeApp"

echo "Signing egresscoped for passwordless Service Mode self-upgrade..."
DAEMON_SIG_PATH="${APP_BUNDLE}/Contents/Resources/egresscoped.sig"
DAEMON_PUB_PATH="${APP_BUNDLE}/Contents/Resources/egresscoped.pub"
(
  cd "${ROOT_DIR}/daemon"
  go run ./cmd/egresscope-sign \
    -bin "${APP_BUNDLE}/Contents/MacOS/egresscoped" \
    -build "${APP_BUILD}" \
    -sig-out "${DAEMON_SIG_PATH}" \
    -pub-out "${DAEMON_PUB_PATH}"
  go run ./cmd/egresscope-sign \
    -verify \
    -bin "${APP_BUNDLE}/Contents/MacOS/egresscoped" \
    -sig "${DAEMON_SIG_PATH}" \
    -pub "${DAEMON_PUB_PATH}"
)

# Sign the outer bundle WITHOUT --deep so Contents/MacOS/egresscoped bytes stay identical to egresscoped.sig.
codesign --force --sign - "${APP_BUNDLE}"
codesign --verify --deep --strict "${APP_BUNDLE}"
(
  cd "${ROOT_DIR}/daemon"
  go run ./cmd/egresscope-sign \
    -verify \
    -bin "${APP_BUNDLE}/Contents/MacOS/egresscoped" \
    -sig "${DAEMON_SIG_PATH}" \
    -pub "${DAEMON_PUB_PATH}"
)

echo "Verifying binary architectures (expected: ${TARGET_ARCH})..."
for bin in \
  "${APP_BUNDLE}/Contents/MacOS/EgresscopeApp" \
  "${APP_BUNDLE}/Contents/MacOS/egresscoped"
do
  arch_info="$(lipo -info "${bin}")"
  echo "  ${arch_info}"
  case "${TARGET_ARCH}" in
    universal)
      if [[ "${arch_info}" != *"arm64"* ]] || [[ "${arch_info}" != *"x86_64"* ]]; then
        echo "ERROR: expected universal (arm64 + x86_64) binary at ${bin}, got: ${arch_info}" >&2
        exit 1
      fi
      ;;
    arm64)
      if [[ "${arch_info}" != *"arm64"* ]]; then
        echo "ERROR: expected arm64 binary at ${bin}, got: ${arch_info}" >&2
        exit 1
      fi
      ;;
    x86_64)
      if [[ "${arch_info}" != *"x86_64"* ]]; then
        echo "ERROR: expected x86_64 binary at ${bin}, got: ${arch_info}" >&2
        exit 1
      fi
      ;;
  esac
done

echo "Built and signed: ${APP_BUNDLE} (${TARGET_ARCH})"
