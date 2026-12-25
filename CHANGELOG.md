# Changelog

All notable changes to Egresscope are documented in this file.

## [Unreleased]

### Added

- **macOS Client (`0.2.2`)**: Menu-bar-only (`LSUIElement`) mode with optional Dock icon toggle; native in-app "检查更新" (GitHub Releases architecture-aware `.dmg` download, streaming `CryptoKit` SHA-256 verification, Markdown release notes); independent System Proxy & TUN toggles allowing simultaneous coexistence; Service Mode binary SHA-256 mismatch detection and smooth in-place upgrade.
- **Orthogonal Proxy ⊥ Tailscale Architecture & Unified Global Upstream (macOS / Android / iOS)**: Independent `ProxyEnabled` and `Tailscale.Enabled` controls so users can run Tailscale mesh without hijacking public internet routing; macOS Scoped Tailscale TUN (`100.64.0.0/10` + `/etc/resolver` MagicDNS) coexists cleanly with external proxies; unified global Tailscale "上游代理" (`defaultUpstream`) selector across macOS, Android, and iOS (replacing legacy per-profile Tailscale overrides).
- **Security & Coexistence Hardening**: Loopback `Host`/`Origin` DNS-rebinding guard on local daemon IPC; tightened `runtime.json` and `sysproxy-active.json` to `0600`; prevented `sysproxy.Disable()` from disabling external proxy apps (e.g., Surge); User Mode Tailscale CGNAT forwarding via system proxy.
- **CI Quality Gates & Unified Versioning**: Added `.github/workflows/ci.yml` (Go core/mobile tests, macOS `swift test`, Android Gradle unit tests, Docker Python/Node tests & Vite build), gated Docker image publishing on tests, added cross-client default rule-set catalog sync checks, and centralized client versioning in `APP_VERSION`.
- Administrator-only proxy access settings with live HTTP/SOCKS5 endpoints, authentication accounts, copy actions, and on-demand password reveal. Credential responses are not cached.
- One-click terminal exports for `BASIC_PROXY`, uppercase/lowercase HTTP, HTTPS and SOCKS proxy variables, and `NO_PROXY`, with URL-encoded credentials and shell-safe quoting.

### Fixed

- **Android APK Upgrade Hang Fix & In-App Installer**: Excluded system and OEM package installers / install-time cloud verifiers (`com.miui.packageinstaller`, `com.miui.securitycenter`, `com.oplus.appdetail`, etc.) from `EgresscopeVpnService`, bounded `onDestroy()` TUN teardown so `tun0` always closes immediately without disk I/O stalls, and added native in-app APK downloading (with `SHA256SUMS.txt` verification) that automatically disconnects VPN before invoking `PackageInstaller`.
- Fixed iOS Tailscale runtime state matching (`connected`/`needs_login`/`needs_approval`/`starting`/`error`) and added auth URL actions and Exit Node toggle parity.
- Removed redundant Tailscale standalone coexistence banners and third-party proxy hints in the macOS UI.
- Fixed desktop/tablet vertical scrolling and anchored wide-screen page scrollbars to the viewport right edge on the Docker console's Subscriptions, Strategies, and Gateway tabs, and refined tablet responsive grids.
- Allow gateway subscriptions that do not cover every configured country. Preserve rules and policy topology; empty regional node groups retain explicit fallbacks or use `REJECT` instead of preventing activation.
- Report reject-only regional strategies as unavailable, with an explicit unavailable-node label.

## [0.4.1] - 2026-08-21

### Fixed

- Keep merged Surge and Clash/Mihomo delivery URLs available when automatic combo exit rotation is paused. Delivery URLs are revoked only by rotating their token or deleting the combo.

## [0.4.0] - 2026-08-21

### Added

- Owner-scoped combined profiles that merge multiple subscriptions into one Clash/Surge delivery and one optional gateway source.
- Deterministic country- and city-aware exit rotation with health, latency, provider-usage, and diversity preferences.
- Offline/online GeoIP resolution, manual region correction, and gateway exit probing.
- Web-managed mihomo kernel staging, verification, switching, and rollback.
- One-time subscription-link lifecycle support with persisted usage snapshots and provider-health events.

### Changed

- Dashboard live data refreshes once per second without overlapping requests; chart animation is disabled during live updates.
- Dashboard historical aggregation is cached while live connections and rates remain current, reducing control-plane latency.
- Rotation now closes only connections affected by a changed regional selector so new requests cannot coexist indefinitely on stale exits.
- Strategy, node, rule, and traffic displays preserve provider emoji and use consistent inferred region flags when needed.
- Wide desktop, tablet, and mobile layouts expose denser operational information without page-level overflow.

### Security

- Combination ownership and delivery tokens are enforced server-side; ordinary users can only combine their own subscriptions.
- GeoIP and kernel downloads are size-limited, validated, and isolated from sensitive controller configuration.
- Public release packaging excludes local design QA, audit screenshots, runtime databases, secrets, and deployment handoff notes.

## [0.3.0] - 2026-08-18

### Added

- Durable connection history, device-to-destination attribution, and monthly/yearly traffic accounting.
- Traffic anomaly guard with a configurable time window, threshold, and response policy.
- Ordered rule sets, custom override rules, rule validation, and optional GitHub synchronization.
- Subscription filtering, renaming rules, delivery links, and optional DeepSeek/OpenRouter suggestions.
- Multi-user roles, device visibility, self-service password changes, and random password generation.
- Strategy delay tests, selector changes, affected-connection reconnection, and editable secondary selectors.
- Responsive desktop, tablet, and mobile management interfaces.

### Changed

- Traffic charts and device analysis now report accumulated bytes instead of long-period average speed.
- Connection tables show the effective exit node while retaining rule and policy details in drill-down views.
- Infrastructure sources are excluded from device and live-connection lists without removing their bytes from gateway totals.
- The production Compose deployment is pinned to the `0.3.0` panel image and uses durable `/data` storage.

### Security

- Hardened subscription fetching against private-network targets, oversized responses, and credential-bearing error messages.
- Added login throttling, revocable sessions, production secret validation, secure-cookie defaults, and delivery-link rotation.
- Reduced container privileges and documented HTTPS, controller isolation, backup, and sensitive-log requirements.
