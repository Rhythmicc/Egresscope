import Foundation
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
}
