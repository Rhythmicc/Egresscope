<p align="center">
  <img src="../docs/assets/icon.png" width="64" height="64" alt="Egresscope" />
</p>

<h1 align="center">Egresscope Clients</h1>

All Egresscope client distributions live under `clients/`: the self-hosted **Docker / Web gateway control plane** (`clients/docker`) and the native **macOS** & **Android** desktop/mobile clients sharing a unified Go core ([`clients/core`](core)) for subscription management, canonical routing templates, custom rules & rule-sets with instant hot-reload/rollback, GeoIP, and built-in Tailscale / Headscale (`tsnet`) mesh coexistence.

> **Licenses**:
> - [`clients/docker/`](docker) is licensed under the **GNU Affero General Public License v3.0 or later ([`../LICENSE`](../LICENSE))**.
> - Native clients and shared Go core (`core/`, `macos/`, `android/`) are licensed under the **GNU General Public License v3.0 ([`clients/LICENSE`](LICENSE))** for full compatibility with the embedded [Mihomo](https://github.com/MetaCubeX/mihomo) core.

## Directory Layout

| Directory | License | Description |
| --- | --- | --- |
| [`clients/docker`](docker) | AGPL-3.0 | Self-hosted Docker Compose + FastAPI + React/Vite Web control plane and persistent traffic audit gateway |
| [`clients/core`](core) | GPL-3.0 | Shared Go packages (`config`, `profile`, `tailscale`, `core`, `api`, `sysproxy`, `service`) used by both macOS and Android |
| [`clients/macos`](macos) | GPL-3.0 | Native macOS SwiftUI client + `egresscoped` Go supervisor daemon (Apple Silicon `arm64` & `universal` builds, macOS 14+) |
| [`clients/android`](android) | GPL-3.0 | Native Android Kotlin + Jetpack Compose client + NDK-compiled embedded Mihomo/tsnet core (`libegresscope.so`) over `VpnService` (Android 7.0+ / API 24+) |
| [`clients/ios`](ios) | GPL-3.0 | Native iOS SwiftUI client + `NEPacketTunnelProvider` embedding Go/Mihomo/Smart/tsnet (`EgresscopeCore.xcframework`, iOS 16+) |

## Release Artifacts

Prebuilt binaries are published on [GitHub Releases](https://github.com/Rhythmicc/Egresscope/releases) under `app-v*` tags:

- **macOS (Apple Silicon slim)**: `Egresscope-v<ver>-macos-arm64.dmg` — native `arm64` only, smaller download for M1/M2/M3/M4+ Macs.
- **macOS (Universal)**: `Egresscope-v<ver>-macos-universal.dmg` — native `arm64` + `x86_64` (`GOAMD64=v1` compatible Mihomo + `minos 14.0` Go/Swift slices) for both Apple Silicon and Intel Macs.
- **Android (ARM64 slim)**: `Egresscope-v<ver>-android-arm64-v8a.apk` — recommended for modern 64-bit ARM Android phones.
- **Android (Universal)**: `Egresscope-v<ver>-android-universal.apk` — includes `arm64-v8a` and `x86_64` native libraries.
- **iOS (Unsigned IPA)**: `Egresscope-v<ver>-ios-unsigned.ipa` — for TrollStore, ESign, Feather, SideStore, or local/paid Apple Developer signing (requires Network Extension + App Groups capability).
- **iOS (Signed IPA, optional)**: `Egresscope-v<ver>-ios-signed.ipa` — built automatically when Apple signing secrets are configured in GitHub Actions.

### macOS First-Launch Gatekeeper Fix

Prebuilt macOS `.dmg` packages use ad-hoc signing (not notarized with a paid Apple Developer ID). On first launch after downloading, macOS Gatekeeper may report **"Egresscope is damaged and can't be opened"** or **"Apple could not verify Egresscope"**:

1. **Recommended (Terminal)** — drag `Egresscope.app` into `/Applications`, then clear the download quarantine attribute (use `/usr/bin/xattr` explicitly so Homebrew/Python `xattr`, which lacks `-r`, does not shadow macOS's built-in binary):

   ```bash
   /usr/bin/xattr -dr com.apple.quarantine /Applications/Egresscope.app
   ```

   If macOS still refuses to launch, re-apply a local ad-hoc signature:

   ```bash
   /usr/bin/codesign --force --deep --sign - /Applications/Egresscope.app
   ```

2. **System Settings (GUI)** — when prompted that the developer cannot be verified, open **System Settings → Privacy & Security**, scroll to **Security**, and click **Open Anyway** next to `Egresscope`.

### Android Sideload & Google Play Protect Notice

Prebuilt Android `.apk` packages are distributed directly via GitHub Releases (not Google Play) and request `BIND_VPN_SERVICE`. If Google Play Protect shows a sideload warning on installation, verify the downloaded APK against `SHA256SUMS.txt` on the Release page and tap **More details → Install anyway**.

## Building From Source

### Docker / Web Gateway Control Plane

```bash
cd clients/docker
npm ci
npm run build
npm run test:proxy
python3 -m unittest discover -s tests -v
docker compose config
```

See [`clients/docker/README.md`](docker/README.md) for deployment and `.env` configuration.

### Shared Go Core Tests

```bash
cd clients/core
go test -v ./...
```

### macOS (`arm64` & `universal` DMGs)

```bash
cd clients/macos
make test
make dmg TARGET_ARCH=arm64      # dist/Egresscope-v0.1.0-macos-arm64.dmg
make dmg TARGET_ARCH=universal  # dist/Egresscope-v0.1.0-macos-universal.dmg
# Or build both:
make dmg-all
```

### Android (`arm64-v8a` & `universal` APKs)

Requires JDK 17, Go 1.25+, Android SDK (API 35), Build-Tools 35, and Android NDK r27+:

```bash
cd clients/android
./scripts/build-apk.sh
```

Outputs verified release APKs under `clients/android/dist/`.

### iOS (`unsigned` & optional `signed` IPAs)

Requires macOS, Xcode 16+, Go 1.25+, and `xcodegen` (`brew install xcodegen`):

```bash
cd clients/ios
./scripts/build-ipa.sh
```

See [`clients/ios/README.md`](ios/README.md) for IPA signing instructions and CI certificate secrets.
