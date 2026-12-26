#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DIST_DIR="${ROOT_DIR}/dist"
REPO_VERSION_FILE="${ROOT_DIR}/../../APP_VERSION"
DEFAULT_APP_VERSION="0.2.2"
if [[ -f "${REPO_VERSION_FILE}" ]]; then
  DEFAULT_APP_VERSION="$(tr -d '[:space:]' < "${REPO_VERSION_FILE}")"
fi
APP_VERSION="${APP_VERSION:-${DEFAULT_APP_VERSION}}"
APP_BUILD="${APP_BUILD:-17}"

export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home}"
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
export PATH="${JAVA_HOME}/bin:${ANDROID_HOME}/build-tools/35.0.0:${PATH}"

if [[ "${SKIP_CORE_BUILD:-0}" != "1" ]]; then
  "${ROOT_DIR}/scripts/build-core.sh"
fi

# Prepare release signing keystore:
# 1. Explicit EGRESSCOPE_KEYSTORE_PATH
# 2. Base64-encoded ANDROID_KEYSTORE_BASE64 (used in GitHub Actions CI)
# 3. Local developer fallback ~/.egresscope/android-release.jks (blocked on CI to prevent ephemeral random certs)
KEYSTORE_DIR="${HOME}/.egresscope"
TEMP_KEYSTORE_FILE=""
if [[ -n "${EGRESSCOPE_KEYSTORE_PATH:-}" ]]; then
  KEYSTORE_PATH="${EGRESSCOPE_KEYSTORE_PATH}"
elif [[ -n "${ANDROID_KEYSTORE_BASE64:-}" ]]; then
  TEMP_KEYSTORE_FILE="$(mktemp "${TMPDIR:-/tmp}/egresscope-ks.XXXXXX.jks")"
  chmod 0600 "${TEMP_KEYSTORE_FILE}"
  printf '%s' "${ANDROID_KEYSTORE_BASE64}" | tr -d '[:space:]' | base64 --decode > "${TEMP_KEYSTORE_FILE}"
  KEYSTORE_PATH="${TEMP_KEYSTORE_FILE}"
else
  KEYSTORE_PATH="${KEYSTORE_DIR}/android-release.jks"
fi
KEYSTORE_PASS="${EGRESSCOPE_KEYSTORE_PASSWORD:-egresscope-release-keystore}"
KEY_ALIAS="${EGRESSCOPE_KEY_ALIAS:-egresscope}"
KEY_PASS="${EGRESSCOPE_KEY_PASSWORD:-${KEYSTORE_PASS}}"

if [[ ! -f "${KEYSTORE_PATH}" ]]; then
  if [[ "${CI:-}" == "true" || "${GITHUB_ACTIONS:-}" == "true" ]]; then
    echo "ERROR: Android release keystore missing in CI! Configure ANDROID_KEYSTORE_BASE64 secret so releases always keep a consistent signing certificate." >&2
    exit 1
  fi
  mkdir -p "${KEYSTORE_DIR}"
  chmod 0700 "${KEYSTORE_DIR}"
  echo "Generating local Android release signing keystore at ${KEYSTORE_PATH}..."
  keytool -genkeypair -v \
    -keystore "${KEYSTORE_PATH}" \
    -storepass "${KEYSTORE_PASS}" \
    -alias "${KEY_ALIAS}" \
    -keypass "${KEY_PASS}" \
    -keyalg RSA -keysize 2048 -validity 10000 \
    -dname "CN=Egresscope, OU=OpenSource, O=Egresscope, L=Global, S=Global, C=US" >/dev/null 2>&1
fi

export EGRESSCOPE_KEYSTORE_PATH="${KEYSTORE_PATH}"
export EGRESSCOPE_KEYSTORE_PASSWORD="${KEYSTORE_PASS}"
export EGRESSCOPE_KEY_ALIAS="${KEY_ALIAS}"
export EGRESSCOPE_KEY_PASSWORD="${KEY_PASS}"

cd "${ROOT_DIR}"

if [[ ! -x "${ROOT_DIR}/gradlew" ]]; then
  echo "Generating Gradle wrapper (8.11.1)..."
  gradle wrapper --gradle-version 8.11.1
fi

echo "Running Android unit tests and building release APKs..."
./gradlew --no-daemon testReleaseUnitTest assembleRelease \
  -PappVersion="${APP_VERSION}" \
  -PappVersionCode="${APP_BUILD}"

mkdir -p "${DIST_DIR}"
APK_OUT="${ROOT_DIR}/app/build/outputs/apk/release"
ARM64_SRC="${APK_OUT}/app-arm64-v8a-release.apk"
UNIV_SRC="${APK_OUT}/app-universal-release.apk"

ARM64_DST="${DIST_DIR}/Egresscope-v${APP_VERSION}-android-arm64-v8a.apk"
UNIV_DST="${DIST_DIR}/Egresscope-v${APP_VERSION}-android-universal.apk"

ZIPALIGN="$(find "${ANDROID_HOME}/build-tools" -name zipalign | sort -V | tail -n 1)"
APKSIGNER="$(find "${ANDROID_HOME}/build-tools" -name apksigner | sort -V | tail -n 1)"
AAPT2="$(find "${ANDROID_HOME}/build-tools" -name aapt2 | sort -V | tail -n 1)"

SIGN_STAGE="$(mktemp -d)"
cleanup_stage() {
  rm -rf "${SIGN_STAGE}"
  if [[ -n "${TEMP_KEYSTORE_FILE:-}" && -f "${TEMP_KEYSTORE_FILE}" ]]; then
    rm -f "${TEMP_KEYSTORE_FILE}"
  fi
}
trap cleanup_stage EXIT

resign_canonical_apk() {
  local src="$1"
  local dst="$2"
  local base
  base="$(basename "${dst}")"
  local tmp_unsigned="${SIGN_STAGE}/${base}.unsigned.apk"
  local tmp_aligned="${SIGN_STAGE}/${base}.aligned.apk"

  cp "${src}" "${tmp_unsigned}"
  # Strip AGP Signflinger signature/metadata entries so apksigner writes canonical v1+v2+v3 blocks cleanly.
  zip -qd "${tmp_unsigned}" \
    "META-INF/MANIFEST.MF" \
    "META-INF/CERT.SF" \
    "META-INF/CERT.RSA" \
    "META-INF/*.SF" \
    "META-INF/*.RSA" \
    "META-INF/*.DSA" \
    "META-INF/*.EC" \
    "META-INF/com/android/build/gradle/*" \
    "META-INF/version-control-info.textproto" >/dev/null 2>&1 || true

  "${ZIPALIGN}" -f -p 4 "${tmp_unsigned}" "${tmp_aligned}"
  "${APKSIGNER}" sign \
    --ks "${KEYSTORE_PATH}" \
    --ks-pass "pass:${KEYSTORE_PASS}" \
    --ks-key-alias "${KEY_ALIAS}" \
    --key-pass "pass:${KEY_PASS}" \
    --v1-signer-name CERT \
    --min-sdk-version 21 \
    --v1-signing-enabled true \
    --v2-signing-enabled true \
    --v3-signing-enabled true \
    --v4-signing-enabled false \
    --out "${dst}" \
    "${tmp_aligned}"
}

echo "Re-aligning and canonically signing release APKs (v1+v2+v3)..."
resign_canonical_apk "${ARM64_SRC}" "${ARM64_DST}"
resign_canonical_apk "${UNIV_SRC}" "${UNIV_DST}"

echo "Verifying APK alignment, signatures, and metadata..."
for apk in "${ARM64_DST}" "${UNIV_DST}"; do
  echo "--- ${apk} ---"
  "${ZIPALIGN}" -c -p 4 "${apk}"
  "${APKSIGNER}" verify --verbose --print-certs --min-sdk-version 21 "${apk}"
  jarsigner -verify "${apk}"
  "${AAPT2}" dump badging "${apk}" | grep -E '^(package:|sdkVersion:|targetSdkVersion:|native-code:|uses-permission:)'
  unzip -l "${apk}" | grep -E 'libegresscope\.so|geoip\.metadb'
done

ls -lh "${ARM64_DST}" "${UNIV_DST}"
if command -v shasum >/dev/null 2>&1; then
  shasum -a 256 "${ARM64_DST}" "${UNIV_DST}"
else
  sha256sum "${ARM64_DST}" "${UNIV_DST}"
fi
