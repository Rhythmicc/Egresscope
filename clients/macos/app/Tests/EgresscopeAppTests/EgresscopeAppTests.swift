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
}
