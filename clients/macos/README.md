# Egresscope for macOS

Standalone macOS client for Egresscope delivery URLs, standard Clash/Mihomo subscriptions, and local YAML profiles. Built with a high-efficiency **Go (`egresscoped`)** supervisor daemon + **SwiftUI (`EgresscopeApp`)** native macOS app featuring **Liquid Glass** (`macOS 26+`, with solid high-contrast fallback on older macOS and Reduce Transparency), embedding the official **Mihomo** core (`v1.19.34`).

## Highlights

- **Native macOS UX & Liquid Glass (Light / Dark / Reduce Transparency)**:
  - Cohesive `NavigationSplitView` workspace across Overview, Nodes (adaptive multi-column node cards), Profiles (URL + drag-and-drop YAML import), Connections, Logs, Settings, and Menu Bar popover.
  - Uses macOS 26 `.glassEffect` & `GlassEffectContainer` backed by explicit adaptive semantic colors (`EgressTheme`) so Light Mode, Dark Mode, and Reduce Transparency all maintain high contrast.
- **Performance Architecture**:
  - Split SwiftUI `TelemetryStore` isolates 1 Hz speed, chart, and connection counters from structural `AppState` updates so background ticks do not re-render node grids, settings forms, or logs.
  - Adaptive polling: 1.0s cadence when the window or menu bar popover is active; 5.0s cadence when idle in the background, waking immediately on app activation.
  - Cached Mihomo connection summaries (`<900ms`), cached `launchctl` service status (`15s`), fast binary stat cache on startup (`os.Stat` size+mtime check before SHA-256), and reusable `ISO8601DateFormatter` / `DateFormatter` instances.
- **Standalone Profile & Security Model**:
  - Imports standard Clash/Mihomo subscription URLs (including LAN Egresscope URLs) or local YAML files (`subscription` / `local_yaml`) directly into Mac's embedded Mihomo `v1.19.34` core.
  - Rejects configs whose proxies only point to loopback addresses (`127.0.0.1` / `localhost`).
  - Redacts subscription tokens/credentials across API responses, UI, and error messages; stores local state and YAML files with `0600` permissions; automatically rolls back on failed import/refresh/switch.
- **System Proxy Mode & One-Click TUN Mode**:
  - **User Mode**: runs out of the box without root; sets HTTP/HTTPS/SOCKS system proxies on eligible active `en*` Wi-Fi/Ethernet interfaces while filtering out virtual/VPN interfaces.
  - **Service Mode (`com.egresscope.daemon`)**: optional one-time macOS administrator authorization installs `/Library/LaunchDaemons/com.egresscope.daemon.plist` so toggling `utun` TUN mode needs no repeated password prompts.

## Build & Package

Requirements: macOS 14+ (Universal binary supporting both Apple Silicon `arm64` and Intel `x86_64`), Xcode / Swift 5.10+, Go 1.25+.

```bash
cd egresscope-mac
make download-core   # Downloads official mihomo v1.19.34 (arm64 + amd64-compatible) + geoip.metadb into build/core/
make test            # Runs Go daemon unit tests
make bundle          # Builds Universal (arm64 + x86_64) Go + SwiftUI release binaries and ad-hoc signs dist/Egresscope.app
make dmg             # Builds and verifies dist/Egresscope-0.1.0-universal.dmg
```

To build a single-architecture bundle or DMG, pass `TARGET_ARCH=arm64` or `TARGET_ARCH=x86_64`:

```bash
make bundle TARGET_ARCH=x86_64
make dmg TARGET_ARCH=arm64
```

Open the bundled app:

```bash
open dist/Egresscope.app
```
