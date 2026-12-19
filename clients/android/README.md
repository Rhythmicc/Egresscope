# Egresscope for Android

Native Android client built with **Kotlin + Jetpack Compose** (beUI Light/Dark aesthetic) and an **in-process Go core (`libegresscope.so`)** embedding [Mihomo](https://github.com/MetaCubeX/mihomo) (`v1.19.34`) + `tsnet` Tailscale / Headscale mesh networking inside a single Android `VpnService`.

## Highlights

- **Single-VPN Proxy + Built-in Tailscale / Headscale Coexistence**: Runs `tsnet` inside the same process and routes `100.64.0.0/10` & MagicDNS suffixes cleanly through the embedded Tailscale bridge while `VpnService.Builder.addDisallowedApplication` + `VpnService.protect` prevent outbound routing loops.
- **Unified Egresscope Subscriptions & Rules**: Supports Clash/Mihomo subscription URLs and local YAML files, 37 built-in rule-sets, custom visual/expression rules with instant hot-reload & atomic rollback, and one-tap quick-add rules from active connections.
- **Quick Settings Tile & Foreground Service**: Toggle VPN directly from the Android Quick Settings shade with persistent notification controls.
- **Offline GeoIP**: Bundles `geoip.metadb` in APK assets and seeds it automatically on first launch.

## Build Requirements

- JDK 17
- Go 1.25+
- Android SDK Platform 35, Build-Tools 35.0.0, Android NDK r27+ (`27.2.12479018`)

## Build & Verify

```bash
cd clients/android
./scripts/build-core.sh   # Cross-compiles arm64-v8a & x86_64 libegresscope.so via NDK
./scripts/build-apk.sh    # Runs unit tests, builds & signs arm64-v8a + universal APKs, verifies with apksigner
```
