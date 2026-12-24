#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
IOS_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
BUILD_DIR="${IOS_DIR}/build"
DIST_DIR="${IOS_DIR}/dist"
DERIVED_DIR="${BUILD_DIR}/DerivedData"

REPO_VERSION_FILE="${ROOT_DIR}/../../APP_VERSION"
DEFAULT_APP_VERSION="0.2.2"
if [[ -f "${REPO_VERSION_FILE}" ]]; then
  DEFAULT_APP_VERSION="$(tr -d '[:space:]' < "${REPO_VERSION_FILE}")"
fi
APP_VERSION="${APP_VERSION:-${DEFAULT_APP_VERSION}}"
APP_BUILD="${APP_BUILD:-17}"
APP_BUILD="${APP_BUILD:-12}"
IOS_BUNDLE_ID="${IOS_BUNDLE_ID:-com.egresscope.app}"
IOS_TUNNEL_BUNDLE_ID="${IOS_TUNNEL_BUNDLE_ID:-${IOS_BUNDLE_ID}.PacketTunnel}"
IOS_APP_GROUP="${IOS_APP_GROUP:-group.${IOS_BUNDLE_ID}}"

mkdir -p "${BUILD_DIR}" "${DIST_DIR}"

# 1. Build EgresscopeCore.xcframework + ensure geoip.metadb
"${SCRIPT_DIR}/build-core.sh"

# 2. Generate Xcode project via XcodeGen
if ! command -v xcodegen >/dev/null 2>&1; then
  echo "ERROR: xcodegen is required (brew install xcodegen)" >&2
  exit 1
fi

(
  cd "${IOS_DIR}"
  xcodegen generate --spec project.yml
)

# 3. Build Release app + PacketTunnel.appex for generic iOS device (unsigned first)
rm -rf "${DERIVED_DIR}"
xcodebuild \
  -project "${IOS_DIR}/Egresscope.xcodeproj" \
  -scheme Egresscope \
  -configuration Release \
  -destination "generic/platform=iOS" \
  -derivedDataPath "${DERIVED_DIR}" \
  MARKETING_VERSION="${APP_VERSION}" \
  CURRENT_PROJECT_VERSION="${APP_BUILD}" \
  PRODUCT_BUNDLE_IDENTIFIER="${IOS_BUNDLE_ID}" \
  EGRESSCOPE_APP_GROUP="${IOS_APP_GROUP}" \
  CODE_SIGNING_ALLOWED=NO \
  CODE_SIGNING_REQUIRED=NO \
  CODE_SIGN_IDENTITY="" \
  AD_HOC_CODE_SIGNING_ALLOWED=NO \
  build

PRODUCTS_DIR="${DERIVED_DIR}/Build/Products/Release-iphoneos"
APP_BUNDLE="${PRODUCTS_DIR}/Egresscope.app"
TUNNEL_APPEX="${APP_BUNDLE}/PlugIns/PacketTunnel.appex"

if [[ ! -d "${APP_BUNDLE}" || ! -d "${TUNNEL_APPEX}" ]]; then
  echo "ERROR: Expected ${APP_BUNDLE} and ${TUNNEL_APPEX} after xcodebuild" >&2
  exit 1
fi

# Ensure Info.plist bundle IDs & App Group reflect overrides cleanly (PacketTunnel gets .PacketTunnel suffix).
/usr/libexec/PlistBuddy -c "Set :CFBundleIdentifier ${IOS_BUNDLE_ID}" "${APP_BUNDLE}/Info.plist"
/usr/libexec/PlistBuddy -c "Set :EgresscopeAppGroup ${IOS_APP_GROUP}" "${APP_BUNDLE}/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleIdentifier ${IOS_TUNNEL_BUNDLE_ID}" "${TUNNEL_APPEX}/Info.plist"
/usr/libexec/PlistBuddy -c "Set :EgresscopeAppGroup ${IOS_APP_GROUP}" "${TUNNEL_APPEX}/Info.plist"

# 4. Package unsigned IPA (for TrollStore / ESign / Feather / SideStore / zsign / self-signing)
UNSIGNED_STAGE="${BUILD_DIR}/ipa-unsigned"
UNSIGNED_IPA="${DIST_DIR}/Egresscope-v${APP_VERSION}-ios-unsigned.ipa"
rm -rf "${UNSIGNED_STAGE}" "${UNSIGNED_IPA}"
mkdir -p "${UNSIGNED_STAGE}/Payload"
cp -R "${APP_BUNDLE}" "${UNSIGNED_STAGE}/Payload/Egresscope.app"

(
  cd "${UNSIGNED_STAGE}"
  zip -qry "${UNSIGNED_IPA}" Payload
)
echo "Packaged unsigned IPA: ${UNSIGNED_IPA}"

# 5. Optional CI / Local IPA Signing when P12 + Provisioning Profiles are supplied
if [[ -n "${IOS_P12_BASE64:-}" && -n "${IOS_P12_PASSWORD:-}" && -n "${IOS_APP_PROVISION_BASE64:-}" && -n "${IOS_TUNNEL_PROVISION_BASE64:-}" ]]; then
  echo "Signing credentials detected; building signed IPA..."
  SIGN_TMP="$(mktemp -d)"
  KEYCHAIN_PATH="${SIGN_TMP}/egresscope-signing.keychain-db"
  KEYCHAIN_PASS="$(openssl rand -hex 16)"

  cleanup_signing() {
    security delete-keychain "${KEYCHAIN_PATH}" >/dev/null 2>&1 || true
    rm -rf "${SIGN_TMP}"
  }
  trap cleanup_signing EXIT

  printf '%s' "${IOS_P12_BASE64}" | base64 --decode > "${SIGN_TMP}/cert.p12"
  printf '%s' "${IOS_APP_PROVISION_BASE64}" | base64 --decode > "${SIGN_TMP}/app.mobileprovision"
  printf '%s' "${IOS_TUNNEL_PROVISION_BASE64}" | base64 --decode > "${SIGN_TMP}/tunnel.mobileprovision"

  security create-keychain -p "${KEYCHAIN_PASS}" "${KEYCHAIN_PATH}"
  security set-keychain-settings -lut 21600 "${KEYCHAIN_PATH}"
  security unlock-keychain -p "${KEYCHAIN_PASS}" "${KEYCHAIN_PATH}"
  security import "${SIGN_TMP}/cert.p12" -P "${IOS_P12_PASSWORD}" -A -t cert -f pkcs12 -k "${KEYCHAIN_PATH}"
  security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "${KEYCHAIN_PASS}" "${KEYCHAIN_PATH}" >/dev/null
  security list-keychains -d user -s "${KEYCHAIN_PATH}" "$(security default-keychain -d user | tr -d '\" ')"

  SIGN_IDENTITY="$(security find-identity -v -p codesigning "${KEYCHAIN_PATH}" | awk -F'"' '/1\)/{print $2; exit}')"
  if [[ -z "${SIGN_IDENTITY}" ]]; then
    echo "ERROR: No valid codesigning identity found in IOS_P12_BASE64" >&2
    exit 1
  fi
  echo "Using signing identity: ${SIGN_IDENTITY}"

  # Extract entitlements & actual Bundle IDs / App Group directly from the supplied provisioning profiles.
  security cms -D -i "${SIGN_TMP}/app.mobileprovision" > "${SIGN_TMP}/app-profile.plist"
  security cms -D -i "${SIGN_TMP}/tunnel.mobileprovision" > "${SIGN_TMP}/tunnel-profile.plist"
  /usr/libexec/PlistBuddy -x -c "Print :Entitlements" "${SIGN_TMP}/app-profile.plist" > "${SIGN_TMP}/app.entitlements"
  /usr/libexec/PlistBuddy -x -c "Print :Entitlements" "${SIGN_TMP}/tunnel-profile.plist" > "${SIGN_TMP}/tunnel.entitlements"

  SIGNED_STAGE="${BUILD_DIR}/ipa-signed"
  SIGNED_APP="${SIGNED_STAGE}/Payload/Egresscope.app"
  SIGNED_TUNNEL="${SIGNED_APP}/PlugIns/PacketTunnel.appex"
  SIGNED_IPA="${DIST_DIR}/Egresscope-v${APP_VERSION}-ios-signed.ipa"

  rm -rf "${SIGNED_STAGE}" "${SIGNED_IPA}"
  mkdir -p "${SIGNED_STAGE}/Payload"
  cp -R "${APP_BUNDLE}" "${SIGNED_APP}"

  # Sync bundle IDs & App Group from profile entitlements when explicit team/app IDs are present.
  APP_FULL_ID="$(/usr/libexec/PlistBuddy -c "Print :application-identifier" "${SIGN_TMP}/app.entitlements" 2>/dev/null || true)"
  TUNNEL_FULL_ID="$(/usr/libexec/PlistBuddy -c "Print :application-identifier" "${SIGN_TMP}/tunnel.entitlements" 2>/dev/null || true)"
  PROFILE_GROUP="$(/usr/libexec/PlistBuddy -c "Print :com.apple.security.application-groups:0" "${SIGN_TMP}/app.entitlements" 2>/dev/null || true)"

  if [[ -n "${APP_FULL_ID}" && "${APP_FULL_ID}" != *"*"* ]]; then
    APP_BUNDLE_ID_ACTUAL="${APP_FULL_ID#*.}"
    /usr/libexec/PlistBuddy -c "Set :CFBundleIdentifier ${APP_BUNDLE_ID_ACTUAL}" "${SIGNED_APP}/Info.plist"
  fi
  if [[ -n "${TUNNEL_FULL_ID}" && "${TUNNEL_FULL_ID}" != *"*"* ]]; then
    TUNNEL_BUNDLE_ID_ACTUAL="${TUNNEL_FULL_ID#*.}"
    /usr/libexec/PlistBuddy -c "Set :CFBundleIdentifier ${TUNNEL_BUNDLE_ID_ACTUAL}" "${SIGNED_TUNNEL}/Info.plist"
  fi
  if [[ -n "${PROFILE_GROUP}" ]]; then
    /usr/libexec/PlistBuddy -c "Set :EgresscopeAppGroup ${PROFILE_GROUP}" "${SIGNED_APP}/Info.plist"
    /usr/libexec/PlistBuddy -c "Set :EgresscopeAppGroup ${PROFILE_GROUP}" "${SIGNED_TUNNEL}/Info.plist"
  fi

  cp "${SIGN_TMP}/tunnel.mobileprovision" "${SIGNED_TUNNEL}/embedded.mobileprovision"
  cp "${SIGN_TMP}/app.mobileprovision" "${SIGNED_APP}/embedded.mobileprovision"

  codesign --force --sign "${SIGN_IDENTITY}" --keychain "${KEYCHAIN_PATH}" \
    --entitlements "${SIGN_TMP}/tunnel.entitlements" --timestamp=none "${SIGNED_TUNNEL}"
  codesign --force --sign "${SIGN_IDENTITY}" --keychain "${KEYCHAIN_PATH}" \
    --entitlements "${SIGN_TMP}/app.entitlements" --timestamp=none "${SIGNED_APP}"
  codesign --verify --deep --strict "${SIGNED_APP}"

  (
    cd "${SIGNED_STAGE}"
    zip -qry "${SIGNED_IPA}" Payload
  )
  echo "Packaged signed IPA: ${SIGNED_IPA}"
else
  echo "Signing secrets not configured; skipped signed IPA (unsigned IPA ready)."
fi
