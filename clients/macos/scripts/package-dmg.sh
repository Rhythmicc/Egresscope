#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DIST_DIR="${ROOT_DIR}/dist"
APP_BUNDLE="${DIST_DIR}/Egresscope.app"
SKIP_BUILD="${SKIP_BUILD:-0}"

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

if [[ "${SKIP_BUILD}" != "1" ]]; then
  TARGET_ARCH="${TARGET_ARCH}" "${ROOT_DIR}/scripts/bundle-app.sh"
fi

if [[ ! -d "${APP_BUNDLE}" ]]; then
  echo "Missing app bundle at ${APP_BUNDLE}" >&2
  exit 1
fi

APP_VERSION="${APP_VERSION:-$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "${APP_BUNDLE}/Contents/Info.plist" 2>/dev/null || echo "0.1.0")}"
DMG_PATH="${DIST_DIR}/Egresscope-v${APP_VERSION}-macos-${TARGET_ARCH}.dmg"

STAGING_DIR="$(mktemp -d /tmp/egresscope-dmg-staging.XXXXXX)"
MOUNT_POINT=""
cleanup() {
  if [[ -n "${MOUNT_POINT}" ]] && [[ -d "${MOUNT_POINT}" ]]; then
    hdiutil detach "${MOUNT_POINT}" >/dev/null 2>&1 || true
    rmdir "${MOUNT_POINT}" >/dev/null 2>&1 || true
  fi
  rm -rf "${STAGING_DIR}"
}
trap cleanup EXIT

echo "Staging ${APP_BUNDLE} into ${STAGING_DIR}..."
ditto "${APP_BUNDLE}" "${STAGING_DIR}/Egresscope.app"
ln -s /Applications "${STAGING_DIR}/Applications"

rm -f "${DMG_PATH}"
echo "Creating ${DMG_PATH}..."
hdiutil create -volname "Egresscope" -srcfolder "${STAGING_DIR}" -ov -format UDZO "${DMG_PATH}"

echo "Verifying DMG integrity..."
hdiutil verify "${DMG_PATH}"

MOUNT_POINT="$(mktemp -d /tmp/egresscope-dmg-mnt.XXXXXX)"
hdiutil attach "${DMG_PATH}" -readonly -nobrowse -mountpoint "${MOUNT_POINT}" >/dev/null

echo "Verifying code signature and architectures inside mounted DMG..."
codesign --verify --deep --strict "${MOUNT_POINT}/Egresscope.app"
for bin in \
  "${MOUNT_POINT}/Egresscope.app/Contents/MacOS/EgresscopeApp" \
  "${MOUNT_POINT}/Egresscope.app/Contents/MacOS/egresscoped" \
  "${MOUNT_POINT}/Egresscope.app/Contents/Resources/core/mihomo"
do
  arch_info="$(lipo -info "${bin}")"
  echo "  ${arch_info}"
  if [[ "${TARGET_ARCH}" == "universal" ]] && { [[ "${arch_info}" != *"arm64"* ]] || [[ "${arch_info}" != *"x86_64"* ]]; }; then
    echo "ERROR: mounted DMG binary is not universal: ${bin}" >&2
    exit 1
  fi
done

hdiutil detach "${MOUNT_POINT}" >/dev/null
rmdir "${MOUNT_POINT}"
MOUNT_POINT=""

ls -lh "${DMG_PATH}"
shasum -a 256 "${DMG_PATH}"
