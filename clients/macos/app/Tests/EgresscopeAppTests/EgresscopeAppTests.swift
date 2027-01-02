import Foundation
import CryptoKit
import XCTest
@testable import EgresscopeApp

final class EgresscopeAppTests: XCTestCase {
    func testLogExporterFormatsDiagnosticHeaderAndRedactsSecrets() {
        let context = DiagnosticContext(
            appVersion: "0.2.1 (12)",
            daemonVersion: "0.2.1-12",
            daemonMode: "service",
            running: true,
            tunEnabled: true,
            tunInterfaceActive: true,
            tunDevice: "utun6",
            systemProxy: false,
            tailscaleEnabled: true,
            tailscaleState: "connected",
            tailscaleSelfIP: "100.64.0.4",
            activeProfileName: "Primary"
        )
        let entries = [
            LogEntry(
                timestamp: Date(timeIntervalSince1970: 1_700_000_000),
                source: "daemon",
                level: "info",
                message: "fetching https://user:topsecret@example.com/sub?token=abc123&k=v done"
            ),
            LogEntry(
                timestamp: Date(timeIntervalSince1970: 1_700_000_005),
                source: "mihomo",
                level: "error",
                message: "dial timeout to https://public.example.com/status"
            ),
        ]

        let output = LogExporter.format(
            entries: entries,
            context: context,
            filterSummary: "level=info",
            exportedAt: Date(timeIntervalSince1970: 1_700_000_010)
        )

        XCTAssertTrue(output.contains("# Egresscope Diagnostic Log Export"))
        XCTAssertTrue(output.contains("Daemon Version: 0.2.1-12 (mode=service, running=true)"))
        XCTAssertTrue(output.contains("tunActive=true, tunDevice=utun6"))
        XCTAssertTrue(output.contains("Entries: 2 (filter: level=info)"))
        XCTAssertFalse(output.contains("topsecret"))
        XCTAssertFalse(output.contains("abc123"))
        XCTAssertTrue(output.contains("https://example.com/sub?redacted"))
        XCTAssertTrue(output.contains("https://public.example.com/status"))
    }

    func testLogExporterWritesAndFailsCleanlyOnInvalidDestination() throws {
        let tempDir = FileManager.default.temporaryDirectory.appendingPathComponent("egresscope-log-test-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }

        let targetURL = tempDir.appendingPathComponent(LogExporter.defaultFilename())
        XCTAssertTrue(targetURL.lastPathComponent.hasPrefix("egresscope-logs-"))
        XCTAssertTrue(targetURL.lastPathComponent.hasSuffix(".log"))

        let content = "# test export\n2026-01-01 00:00:00 [INFO] [daemon] hello\n"
        try LogExporter.write(content: content, to: targetURL)
        let readBack = try String(contentsOf: targetURL, encoding: .utf8)
        XCTAssertEqual(readBack, content)

        let badURL = tempDir.appendingPathComponent("nonexistent-dir").appendingPathComponent("out.log")
        XCTAssertThrowsError(try LogExporter.write(content: content, to: badURL))
    }

    func testSettingsValidatorChecksPortAndController() throws {
        let ok = try SettingsValidator.validate(portText: " 7890 ", controllerText: " 127.0.0.1:9090 ")
        XCTAssertEqual(ok.mixedPort, 7890)
        XCTAssertEqual(ok.controllerAddr, "127.0.0.1:9090")

        XCTAssertThrowsError(try SettingsValidator.validate(portText: "0", controllerText: "127.0.0.1:9090")) { err in
            XCTAssertEqual(err as? SettingsValidationError, .invalidPort("0"))
        }
        XCTAssertThrowsError(try SettingsValidator.validate(portText: "70000", controllerText: "127.0.0.1:9090")) { err in
            XCTAssertEqual(err as? SettingsValidationError, .invalidPort("70000"))
        }
        XCTAssertThrowsError(try SettingsValidator.validate(portText: "abc", controllerText: "127.0.0.1:9090")) { err in
            XCTAssertEqual(err as? SettingsValidationError, .invalidPort("abc"))
        }
        XCTAssertThrowsError(try SettingsValidator.validate(portText: "7890", controllerText: "   ")) { err in
            XCTAssertEqual(err as? SettingsValidationError, .emptyController)
        }
    }

    @MainActor
    func testAppStateToastSupportsActionAndDismiss() {
        let state = AppState(status: .empty)
        var actionFired = false
        state.showToast("已导出 3 条日志：test.log", actionLabel: "在 Finder 中显示") {
            actionFired = true
        }
        XCTAssertEqual(state.toastMessage, "已导出 3 条日志：test.log")
        XCTAssertEqual(state.activeToast?.actionLabel, "在 Finder 中显示")
        state.activeToast?.action?()
        XCTAssertTrue(actionFired)

        state.dismissToast()
        XCTAssertNil(state.activeToast)
        XCTAssertNil(state.toastMessage)
    }

    func testMultiProfileDecodingAndSummaryHelpers() throws {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .iso8601

        let multiProfilesJSON = """
        {
          "activeProfileId": "p1",
          "activeProfileIds": ["p1", "p2"],
          "profiles": [
            {"id": "p1", "name": "Alpha", "kind": "subscription", "updatedAt": "2026-12-01T00:00:00Z", "nodeCount": 12},
            {"id": "p2", "name": "Beta", "kind": "subscription", "updatedAt": "2026-12-01T00:00:00Z", "nodeCount": 8}
          ]
        }
        """.data(using: .utf8)!
        let resp = try decoder.decode(ProfilesResponse.self, from: multiProfilesJSON)
        XCTAssertEqual(resp.activeProfileIds, ["p1", "p2"])
        XCTAssertEqual(resp.activeProfileId, "p1")

        let legacyProfilesJSON = """
        {
          "activeProfileId": "p1",
          "profiles": [
            {"id": "p1", "name": "Alpha", "kind": "subscription", "updatedAt": "2026-12-01T00:00:00Z", "nodeCount": 12}
          ]
        }
        """.data(using: .utf8)!
        let legacyResp = try decoder.decode(ProfilesResponse.self, from: legacyProfilesJSON)
        XCTAssertEqual(legacyResp.activeProfileIds, ["p1"])

        let multiStatusJSON = """
        {
          "running": true,
          "proxyRunning": false,
          "tunScope": "tailscale",
          "settings": {"proxyEnabled": false, "tunEnabled": false, "systemProxy": false},
          "activeProfile": {"id": "p1", "name": "Alpha", "kind": "subscription", "updatedAt": "2026-12-01T00:00:00Z", "nodeCount": 12},
          "activeProfileIds": ["p1", "p2"],
          "activeProfiles": [
            {"id": "p1", "name": "Alpha", "kind": "subscription", "updatedAt": "2026-12-01T00:00:00Z", "nodeCount": 12},
            {"id": "p2", "name": "Beta", "kind": "subscription", "updatedAt": "2026-12-01T00:00:00Z", "nodeCount": 8}
          ]
        }
        """.data(using: .utf8)!
        let st = try decoder.decode(DaemonStatus.self, from: multiStatusJSON)
        XCTAssertTrue(st.running)
        XCTAssertFalse(st.proxyRunning)
        XCTAssertFalse(st.settings.proxyEnabled)
        XCTAssertTrue(st.hasActiveProfile)
        XCTAssertEqual(st.tunScope, "tailscale")
        XCTAssertEqual(st.activeTotalNodeCount, 20)
        XCTAssertEqual(st.activeProfileSummaryTitle, "混合节点池 · 2 个订阅")
    }

    func testAppUpdaterVersionComparisonAndNormalization() {
        XCTAssertEqual(AppUpdater.normalizeVersion("app-v0.2.2"), "0.2.2")
        XCTAssertEqual(AppUpdater.normalizeVersion("V0.2.1-beta.1"), "0.2.1")
        XCTAssertEqual(AppUpdater.normalizeVersion("  0.2.0  "), "0.2.0")

        XCTAssertTrue(AppUpdater.isNewerVersion(remote: "app-v0.2.2", current: "0.2.1"))
        XCTAssertTrue(AppUpdater.isNewerVersion(remote: "0.2.10", current: "0.2.2"))
        XCTAssertTrue(AppUpdater.isNewerVersion(remote: "1.0.0", current: "0.9.9"))
        XCTAssertFalse(AppUpdater.isNewerVersion(remote: "app-v0.2.2", current: "0.2.2"))
        XCTAssertFalse(AppUpdater.isNewerVersion(remote: "app-v0.2.1", current: "0.2.2"))
    }

    func testAppUpdaterSelectsArchitectureMatchedDMG() {
        let assets: [GitHubAssetDTO] = [
            GitHubAssetDTO(name: "Egresscope-v0.2.2-android-arm64-v8a.apk", size: 37_000_000, downloadUrl: "https://example.com/a.apk"),
            GitHubAssetDTO(name: "Egresscope-v0.2.2-macos-universal.dmg", size: 60_000_000, downloadUrl: "https://example.com/u.dmg"),
            GitHubAssetDTO(name: "Egresscope-v0.2.2-macos-arm64.dmg", size: 32_000_000, downloadUrl: "https://example.com/arm.dmg"),
            GitHubAssetDTO(name: "SHA256SUMS.txt", size: 512, downloadUrl: "https://example.com/SHA256SUMS.txt"),
        ]

        let armPick = AppUpdater.selectMacOSAsset(assets: assets, preferArm64: true)
        XCTAssertEqual(armPick?.name, "Egresscope-v0.2.2-macos-arm64.dmg")

        let intelPick = AppUpdater.selectMacOSAsset(assets: assets, preferArm64: false)
        XCTAssertEqual(intelPick?.name, "Egresscope-v0.2.2-macos-universal.dmg")

        let armOnlyAssets = [
            GitHubAssetDTO(name: "Egresscope-v0.2.2-macos-arm64.dmg", size: 32_000_000, downloadUrl: "https://example.com/arm.dmg"),
        ]
        XCTAssertNil(AppUpdater.selectMacOSAsset(assets: armOnlyAssets, preferArm64: false))
        XCTAssertEqual(AppUpdater.selectMacOSAsset(assets: armOnlyAssets, preferArm64: true)?.name, "Egresscope-v0.2.2-macos-arm64.dmg")

        let universalOnlyAssets = [
            GitHubAssetDTO(name: "Egresscope-v0.2.2-macos-universal.dmg", size: 60_000_000, downloadUrl: "https://example.com/u.dmg"),
        ]
        XCTAssertEqual(AppUpdater.selectMacOSAsset(assets: universalOnlyAssets, preferArm64: true)?.name, "Egresscope-v0.2.2-macos-universal.dmg")
    }

    func testAppUpdaterSha256ParsingAndFileHashing() throws {
        let validHex = "bf77d71b5b9d115c6476d69d991d48473684c531401228c869b5c1b23e936d20"
        XCTAssertEqual(AppUpdater.extractSha256Hex(from: "sha256:\(validHex.uppercased())"), validHex)
        XCTAssertNil(AppUpdater.extractSha256Hex(from: "sha256:not-a-valid-hash"))

        let checksums = """
        \(validHex)  Egresscope-v0.2.1-macos-arm64.dmg
        157b4c6ac0954dba4a2547aca87ddd53feadfceab10f43b2ae607eb8b2c57ebd *Egresscope-v0.2.1-macos-universal.dmg
        """
        XCTAssertEqual(AppUpdater.parseSha256FromChecksums(checksums, assetName: "Egresscope-v0.2.1-macos-arm64.dmg"), validHex)
        XCTAssertEqual(
            AppUpdater.parseSha256FromChecksums(checksums, assetName: "Egresscope-v0.2.1-macos-universal.dmg"),
            "157b4c6ac0954dba4a2547aca87ddd53feadfceab10f43b2ae607eb8b2c57ebd"
        )
        XCTAssertNil(AppUpdater.parseSha256FromChecksums(checksums, assetName: "missing.dmg"))

        let tempFile = FileManager.default.temporaryDirectory.appendingPathComponent("egresscope-sha-test-\(UUID().uuidString).bin")
        try Data("egresscope".utf8).write(to: tempFile)
        defer { try? FileManager.default.removeItem(at: tempFile) }
        let hash = try AppUpdater.sha256Hex(ofFileAt: tempFile)
        XCTAssertEqual(hash.count, 64)
        XCTAssertEqual(hash, try AppUpdater.sha256Hex(ofFileAt: tempFile))
    }

    func testReleaseNotesParserHandlesMarkdownBlocks() {
        let md = """
        <!-- hidden comment -->
        ## What's Changed
        - Added **check for updates**
          with SHA-256 verification
        1. Fixed Docker scrolling
        ---
        ```bash
        echo ok
        ```
        **Full Changelog**: https://example.com
        """
        let blocks = ReleaseNotesParser.parse(md)
        XCTAssertEqual(blocks, [
            .heading(level: 2, text: "What's Changed"),
            .bullet(marker: "•", text: "Added **check for updates** with SHA-256 verification", indent: 0),
            .bullet(marker: "1.", text: "Fixed Docker scrolling", indent: 0),
            .divider,
            .codeBlock("echo ok"),
            .paragraph("**Full Changelog**: https://example.com"),
        ])
    }

    func testServiceBinaryVerifierDetectsSizeAndSha256Mismatch() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("egresscope-svc-verify-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        let bundled = dir.appendingPathComponent("bundled-egresscoped")
        let installed = dir.appendingPathComponent("installed-egresscoped")
        let missing = dir.appendingPathComponent("missing-egresscoped")

        try Data("egresscoped-v1".utf8).write(to: bundled)
        try Data("egresscoped-v1".utf8).write(to: installed)
        XCTAssertFalse(ServiceBinaryVerifier.binaryDiffers(bundledURL: bundled, installedURL: installed))
        XCTAssertFalse(ServiceBinaryVerifier.binaryDiffers(bundledURL: bundled, installedURL: bundled))
        XCTAssertFalse(ServiceBinaryVerifier.binaryDiffers(bundledURL: bundled, installedURL: missing))

        // Same size, different bytes (SHA-256 path).
        try Data("egresscoped-v2".utf8).write(to: installed)
        XCTAssertTrue(ServiceBinaryVerifier.binaryDiffers(bundledURL: bundled, installedURL: installed))

        // Different size (fast stat path).
        try Data("egresscoped-v2-longer".utf8).write(to: installed)
        XCTAssertTrue(ServiceBinaryVerifier.binaryDiffers(bundledURL: bundled, installedURL: installed))
    }

    func testAgentAccessConfigDefaultsAndMCPJSONGeneration() throws {
        let legacySettingsJSON = #"{"mode":"rule","mixedPort":7890}"#.data(using: .utf8)!
        let decoded = try JSONDecoder().decode(Settings.self, from: legacySettingsJSON)
        XCTAssertTrue(decoded.agent.enabled)
        XCTAssertFalse(decoded.agent.allowHighRisk)
        XCTAssertTrue(decoded.agent.autoRollback)
        XCTAssertFalse(decoded.gatewayMode)

        let gwSettingsJSON = #"{"mode":"rule","mixedPort":7890,"tunEnabled":true,"gatewayMode":true}"#.data(using: .utf8)!
        let decodedGW = try JSONDecoder().decode(Settings.self, from: gwSettingsJSON)
        XCTAssertTrue(decodedGW.gatewayMode)
        XCTAssertTrue(decodedGW.tunEnabled)

        let mcpJSON = AppState.buildLocalMCPConfigJSON(daemonPath: "/Applications/Egresscope.app/Contents/MacOS/egresscoped")
        XCTAssertTrue(mcpJSON.contains("\"egresscope\""))
        XCTAssertTrue(mcpJSON.contains("/Applications/Egresscope.app/Contents/MacOS/egresscoped"))
        XCTAssertTrue(mcpJSON.contains("\"mcp\""))
    }

    func testGatewayDevicesSnapshotDecodingAndSidebarTab() throws {
        XCTAssertTrue(SidebarTab.allCases.contains(.gateway))
        XCTAssertEqual(SidebarTab.gateway.title, "网关")
        XCTAssertEqual(SidebarTab.gateway.systemImage, "wifi.router")

        let payload = #"""
        {
          "gatewayMode": true,
          "gatewayActive": true,
          "allowLan": true,
          "lanIp": "192.168.31.236",
          "mixedPort": 7890,
          "appMode": "rule",
          "availablePolicies": ["DIRECT", "🚀 节点选择", "🇯🇵 日本", "REJECT"],
          "onlineCount": 1,
          "totalCount": 1,
          "devices": [
            {
              "id": "mac:a4:5e:60:01:02:03",
              "mac": "a4:5e:60:01:02:03",
              "ip": "192.168.31.120",
              "name": "客厅 Apple TV",
              "alias": "客厅 Apple TV",
              "vendor": "Apple",
              "icon": "tv",
              "policy": "🇯🇵 日本",
              "effectivePolicy": "🇯🇵 日本",
              "saved": true,
              "online": true,
              "activeConnections": 3,
              "uploadBytes": 1024,
              "downloadBytes": 4096,
              "uploadRate": 128,
              "downloadRate": 512,
              "topHosts": ["youtube.com"],
              "activeChains": ["🇯🇵 Tokyo 01"]
            }
          ]
        }
        """#.data(using: .utf8)!

        let snap = try JSONDecoder().decode(GatewayDevicesSnapshot.self, from: payload)
        XCTAssertTrue(snap.gatewayActive)
        XCTAssertEqual(snap.lanIp, "192.168.31.236")
        XCTAssertEqual(snap.devices.count, 1)
        XCTAssertEqual(snap.devices[0].sfSymbol, "appletv")
        XCTAssertEqual(snap.devices[0].effectivePolicy, "🇯🇵 日本")
    }

    func testMenuBarSpeedFormatterTabularBounds() {
        XCTAssertEqual(MenuBarSpeedFormatter.format(0), "0 B/s")
        XCTAssertEqual(MenuBarSpeedFormatter.format(-128), "0 B/s")
        XCTAssertEqual(MenuBarSpeedFormatter.format(512), "512 B/s")
        XCTAssertEqual(MenuBarSpeedFormatter.format(12_800), "12.5 KB/s")
        XCTAssertEqual(MenuBarSpeedFormatter.format(430_080), "420 KB/s")
        XCTAssertEqual(MenuBarSpeedFormatter.format(3_774_874), "3.6 MB/s")
        XCTAssertEqual(MenuBarSpeedFormatter.format(262_144_000), "250 MB/s")
        XCTAssertEqual(MenuBarSpeedFormatter.format(1_610_612_736), "1.5 GB/s")

        for sample: Int64 in [0, 999, 1024, 102_399, 102_400, 999_999, 1_048_576, 104_857_600, 1_073_741_824] {
            let formatted = MenuBarSpeedFormatter.format(sample)
            XCTAssertLessThanOrEqual(formatted.count, 9, "Rate \(formatted) exceeded 9-char budget")
        }
    }

    func testMenuBarStatusRendererZeroJitterAndStyles() {
        XCTAssertEqual(MenuBarDisplayStyle.resolve("unknown"), .iconAndSpeed)
        XCTAssertEqual(MenuBarDisplayStyle.resolve("icon_flag_speed"), .iconFlagAndSpeed)
        XCTAssertEqual(MenuBarDisplayStyle.resolve("icon_only"), .iconOnly)
        XCTAssertTrue(MenuBarDisplayStyle.iconAndSpeed.showsLiveSpeed)
        XCTAssertTrue(MenuBarDisplayStyle.iconFlagAndSpeed.showsLiveSpeed)
        XCTAssertFalse(MenuBarDisplayStyle.iconOnly.showsLiveSpeed)

        let states: [MenuBarVisualState] = [
            .disconnected,
            .tailscaleOnly,
            .systemProxy,
            .tunProxy(gateway: false),
            .tunProxy(gateway: true),
        ]
        for state in states {
            let idleSpeed = MenuBarStatusRenderer.renderImage(
                style: .iconAndSpeed,
                visualState: state,
                upBytesPerSec: 0,
                downBytesPerSec: 0
            )
            let burstSpeed = MenuBarStatusRenderer.renderImage(
                style: .iconAndSpeed,
                visualState: state,
                upBytesPerSec: 12_800_000,
                downBytesPerSec: 88_600_000
            )
            XCTAssertEqual(idleSpeed.size.height, MenuBarStatusRenderer.barHeight)
            XCTAssertEqual(idleSpeed.size.width, MenuBarStatusRenderer.iconAndSpeedWidth)
            XCTAssertEqual(idleSpeed.size, burstSpeed.size, "Menu bar width must remain constant to prevent jitter")
            XCTAssertTrue(idleSpeed.isTemplate)
            XCTAssertTrue(burstSpeed.isTemplate)

            let iconOnly = MenuBarStatusRenderer.renderImage(
                style: .iconOnly,
                visualState: state,
                upBytesPerSec: 1024,
                downBytesPerSec: 2048
            )
            XCTAssertEqual(iconOnly.size, NSSize(width: MenuBarStatusRenderer.iconOnlyWidth, height: MenuBarStatusRenderer.barHeight))
            XCTAssertTrue(iconOnly.isTemplate)

            let flagAndSpeed = MenuBarStatusRenderer.renderImage(
                style: .iconFlagAndSpeed,
                visualState: state,
                upBytesPerSec: 24_500,
                downBytesPerSec: 4_820_000,
                flagBadge: "🇺🇸"
            )
            XCTAssertEqual(flagAndSpeed.size, NSSize(width: MenuBarStatusRenderer.iconFlagAndSpeedWidth, height: MenuBarStatusRenderer.barHeight))
            XCTAssertFalse(flagAndSpeed.isTemplate, "Color flag badge must disable template masking")
        }

        XCTAssertEqual(MenuBarStatusRenderer.leadingFlagEmoji(in: "🇺🇸 美国-01"), "🇺🇸")
        XCTAssertEqual(MenuBarStatusRenderer.leadingFlagEmoji(in: "🇯🇵 Tokyo"), "🇯🇵")
        XCTAssertNil(MenuBarStatusRenderer.leadingFlagEmoji(in: "US-West-03"))

        // Verify cache returns identical NSImage instance when formatted rates and state match.
        let cachedA = MenuBarStatusRenderer.renderImage(
            style: .iconAndSpeed,
            visualState: .tunProxy(gateway: false),
            upBytesPerSec: 12_800,
            downBytesPerSec: 4_820_000
        )
        let cachedB = MenuBarStatusRenderer.renderImage(
            style: .iconAndSpeed,
            visualState: .tunProxy(gateway: false),
            upBytesPerSec: 12_801,
            downBytesPerSec: 4_820_000
        )
        XCTAssertTrue(cachedA === cachedB, "Identical formatted menu bar ticks should reuse cached NSImage")
    }

    func testCoreUpdaterEd25519VerificationAndTamperRejection() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("egresscope-core-sig-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        let binURL = dir.appendingPathComponent("egresscoped")
        try Data("signed-egresscoped-v1.19.36".utf8).write(to: binURL)
        let shaHex = try AppUpdater.sha256Hex(ofFileAt: binURL)

        let priv = Curve25519.Signing.PrivateKey()
        let wrongPriv = Curve25519.Signing.PrivateKey()
        let pubHex = priv.publicKey.rawRepresentation.map { String(format: "%02x", $0) }.joined()
        let buildNo = 179890500
        let msg = CoreUpdater.signingMessage(buildNumber: buildNo, sha256Hex: shaHex)
        let sig = try priv.signature(for: msg)
        let sigHex = sig.map { String(format: "%02x", $0) }.joined()
        let sigText = "v1:\(buildNo):\(sigHex)\n"

        // Valid signature passes.
        let verified = try CoreUpdater.verifyEd25519Signature(
            binaryURL: binURL,
            sigText: sigText,
            trustedKeysText: "# comment\n\(pubHex)\n"
        )
        XCTAssertEqual(verified, buildNo)

        // Wrong build number fails.
        XCTAssertThrowsError(
            try CoreUpdater.verifyEd25519Signature(
                binaryURL: binURL,
                sigText: "v1:\(buildNo + 1):\(sigHex)",
                trustedKeysText: pubHex
            )
        ) { err in
            XCTAssertEqual(err as? CoreUpdaterError, .invalidEd25519Signature)
        }

        // Wrong signing key fails.
        let wrongSig = try wrongPriv.signature(for: msg)
        let wrongSigHex = wrongSig.map { String(format: "%02x", $0) }.joined()
        XCTAssertThrowsError(
            try CoreUpdater.verifyEd25519Signature(
                binaryURL: binURL,
                sigText: "v1:\(buildNo):\(wrongSigHex)",
                trustedKeysText: pubHex
            )
        ) { err in
            XCTAssertEqual(err as? CoreUpdaterError, .invalidEd25519Signature)
        }

        // Tampered binary fails.
        let tamperedURL = dir.appendingPathComponent("tampered")
        try Data("evil-binary".utf8).write(to: tamperedURL)
        XCTAssertThrowsError(
            try CoreUpdater.verifyEd25519Signature(
                binaryURL: tamperedURL,
                sigText: sigText,
                trustedKeysText: pubHex
            )
        ) { err in
            XCTAssertEqual(err as? CoreUpdaterError, .invalidEd25519Signature)
        }
    }

    func testCoreUpdaterChannelComparisonLogic() {
        let stableManifest = CoreManifestDTO(
            channel: "stable",
            mihomoVersion: "v1.19.36",
            mihomoRef: "v1.19.36",
            goModuleVersion: "v1.19.36",
            daemonVersion: "0.2.3-179890500",
            buildNumber: 179890500,
            publishedAt: "2027-01-02T16:00:00Z",
            htmlUrl: nil,
            assets: [:]
        )
        let alphaManifest = CoreManifestDTO(
            channel: "alpha",
            mihomoVersion: "alpha-795bfe3",
            mihomoRef: "795bfe3a3cd3",
            goModuleVersion: "v1.19.37-0.20270102-795bfe3a3cd3",
            daemonVersion: "0.2.3-179890600",
            buildNumber: 179890600,
            publishedAt: "2027-01-02T16:05:00Z",
            htmlUrl: nil,
            assets: [:]
        )

        // Stable channel: v1.19.34 -> v1.19.36 offers upgrade.
        XCTAssertTrue(CoreUpdater.shouldOfferCoreUpdate(
            manifest: stableManifest,
            channel: .stable,
            liveCoreVersion: "v1.19.34",
            liveDaemonBuild: 24
        ))
        // Stable channel: already on v1.19.36 -> up-to-date.
        XCTAssertFalse(CoreUpdater.shouldOfferCoreUpdate(
            manifest: stableManifest,
            channel: .stable,
            liveCoreVersion: "v1.19.36",
            liveDaemonBuild: 179890500
        ))
        // Stable channel while currently on Alpha -> offers switch back to Stable.
        XCTAssertTrue(CoreUpdater.shouldOfferCoreUpdate(
            manifest: stableManifest,
            channel: .stable,
            liveCoreVersion: "alpha-795bfe3",
            liveDaemonBuild: 179890600
        ))
        // Alpha channel: v1.19.36 -> alpha-795bfe3 offers upgrade.
        XCTAssertTrue(CoreUpdater.shouldOfferCoreUpdate(
            manifest: alphaManifest,
            channel: .alpha,
            liveCoreVersion: "v1.19.36",
            liveDaemonBuild: 179890500
        ))
        // Alpha channel: already on alpha-795bfe3 -> up-to-date.
        XCTAssertFalse(CoreUpdater.shouldOfferCoreUpdate(
            manifest: alphaManifest,
            channel: .alpha,
            liveCoreVersion: "alpha-795bfe3",
            liveDaemonBuild: 179890600
        ))
    }

    @MainActor
    func testHotUpgradedCoreSuppressesServiceNeedsUpgrade() {
        let baseline = CoreBundledBaseline(
            mihomoVersion: "v1.19.34",
            daemonVersion: "0.2.3-24",
            buildNumber: 24
        )

        // 1. Live Service Mode is running independently hot-upgraded build 179890500 (> bundled 24).
        let hotStatus = DaemonStatus(
            running: true,
            mode: "service",
            privileged: true,
            serviceInstalled: true,
            serviceLoaded: true,
            daemonVersion: "0.2.3-179890500",
            daemonPid: 1001,
            corePid: 1001,
            coreVersion: "v1.19.36",
            lastError: "",
            settings: .default,
            activeProfile: nil,
            traffic: TrafficSample(up: 0, down: 0, timestamp: Date()),
            trafficHistory: [],
            memory: 0,
            uploadTotal: 0,
            downloadTotal: 0,
            sysproxyServices: [],
            tunInterfaceActive: true,
            geoip: .empty
        )
        let hotState = AppState(previewTab: .settings, connected: true, status: hotStatus, bundledBaseline: baseline)
        hotState.serviceBinaryMismatch = true
        XCTAssertTrue(hotState.isRunningHotUpgradedCore)
        XCTAssertFalse(hotState.serviceNeedsUpgrade, "Hot-upgraded core must NOT trigger false Service Mode upgrade prompt")

        // 2. Live Service Mode is older than bundled App (build 20 < bundled 24) -> MUST request upgrade.
        var olderStatus = hotStatus
        olderStatus.daemonVersion = "0.2.3-20"
        olderStatus.coreVersion = "v1.19.33"
        let olderState = AppState(previewTab: .settings, connected: true, status: olderStatus, bundledBaseline: baseline)
        olderState.serviceBinaryMismatch = true
        XCTAssertFalse(olderState.isRunningHotUpgradedCore)
        XCTAssertTrue(olderState.serviceNeedsUpgrade, "Older Service Mode daemon must trigger upgrade prompt")
    }

    func testConnectionRateTrackerComputesDeltasWithoutInitialSpikeAndSortsDeterministically() {
        let baseTime = Date(timeIntervalSince1970: 1_800_000_000)
        let iso = ISO8601DateFormatter()
        iso.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let oldStart = iso.string(from: baseTime.addingTimeInterval(-300))
        let midStart = iso.string(from: baseTime.addingTimeInterval(-10))
        let newStart = iso.string(from: baseTime.addingTimeInterval(0.5))

        let cOld = ProxyConnection(
            id: "c-old",
            metadata: ConnectionMetadata(network: "tcp", type: "Tun", destinationPort: "443", host: "b.example.com"),
            upload: 50_000_000,
            download: 500_000_000,
            start: oldStart,
            chains: ["US-01", "💬 Ai平台"],
            rule: "RuleSet",
            rulePayload: "egresscope-ai"
        )
        let cIdle = ProxyConnection(
            id: "c-idle",
            metadata: ConnectionMetadata(network: "udp", type: "Tun", destinationPort: "443", host: "a.example.com"),
            upload: 1_000,
            download: 2_000,
            start: midStart,
            chains: ["DIRECT"],
            rule: "Match",
            rulePayload: ""
        )

        // Tick 0 (initial tab open): historical 500 MB cumulative must report 0 B/s (no fake spike).
        let snap0 = ConnectionsSnapshot(downloadTotal: 500_002_000, uploadTotal: 50_001_000, memory: 0, connections: [cOld, cIdle])
        let tick0 = ConnectionRateTracker.computeRates(previousTotals: [:], previousAt: nil, snapshot: snap0, now: baseTime)
        XCTAssertEqual(tick0.rates["c-old"], ConnectionRateSample.zero)
        XCTAssertEqual(tick0.rates["c-idle"], ConnectionRateSample.zero)

        // Tick 1 (1.0s later): cOld transferred +20 KB up / +200 KB down; cNew opened 0.5s after baseTime with +10 KB down.
        let cOldNext = ProxyConnection(
            id: "c-old",
            metadata: cOld.metadata,
            upload: 50_020_000,
            download: 500_200_000,
            start: oldStart,
            chains: cOld.chains,
            rule: cOld.rule,
            rulePayload: cOld.rulePayload
        )
        let cNew = ProxyConnection(
            id: "c-new",
            metadata: ConnectionMetadata(network: "tcp", type: "Tun", destinationPort: "443", host: "c.example.com"),
            upload: 500,
            download: 10_000,
            start: newStart,
            chains: ["JP-01", "🇯🇵 日本"],
            rule: "RuleSet",
            rulePayload: "egresscope-jp"
        )
        let snap1 = ConnectionsSnapshot(downloadTotal: 500_212_000, uploadTotal: 50_021_500, memory: 0, connections: [cIdle, cOldNext, cNew])
        let tick1 = ConnectionRateTracker.computeRates(
            previousTotals: tick0.nextTotals,
            previousAt: baseTime,
            snapshot: snap1,
            now: baseTime.addingTimeInterval(1.0)
        )
        XCTAssertEqual(tick1.rates["c-old"], ConnectionRateSample(upBytesPerSec: 20_000, downBytesPerSec: 200_000))
        XCTAssertEqual(tick1.rates["c-idle"], ConnectionRateSample.zero)
        XCTAssertEqual(tick1.rates["c-new"], ConnectionRateSample(upBytesPerSec: 1_000, downBytesPerSec: 20_000))

        // Sort by live speed descending -> c-old (220 KB/s), c-new (21 KB/s), c-idle (0 B/s).
        let bySpeed = ConnectionRateTracker.sortConnections(snap1.connections, rates: tick1.rates, key: .speed, descending: true)
        XCTAssertEqual(bySpeed.map(\.id), ["c-old", "c-new", "c-idle"])

        // Sort by host ascending -> a.example.com (c-idle), b.example.com (c-old), c.example.com (c-new).
        let byHost = ConnectionRateTracker.sortConnections(snap1.connections, rates: tick1.rates, key: .host, descending: false)
        XCTAssertEqual(byHost.map(\.id), ["c-idle", "c-old", "c-new"])

        // Sort by time descending -> newest first (c-new, c-idle, c-old).
        let byTime = ConnectionRateTracker.sortConnections(snap1.connections, rates: tick1.rates, key: .time, descending: true)
        XCTAssertEqual(byTime.map(\.id), ["c-new", "c-idle", "c-old"])

        // Sort by total traffic ascending -> smallest first (c-idle, c-new, c-old).
        let byTrafficAsc = ConnectionRateTracker.sortConnections(snap1.connections, rates: tick1.rates, key: .totalTraffic, descending: false)
        XCTAssertEqual(byTrafficAsc.map(\.id), ["c-idle", "c-new", "c-old"])
    }
}
