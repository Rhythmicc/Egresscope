import Foundation

struct ToastPayload: Identifiable {
    let id = UUID()
    let message: String
    let actionLabel: String?
    let action: (() -> Void)?

    init(message: String, actionLabel: String? = nil, action: (() -> Void)? = nil) {
        self.message = message
        self.actionLabel = actionLabel
        self.action = action
    }
}

enum SettingsValidationError: LocalizedError, Equatable {
    case invalidPort(String)
    case emptyController

    var errorDescription: String? {
        switch self {
        case .invalidPort(let raw):
            return "混合端口「\(raw)」无效，请输入 1–65535 之间的整数。"
        case .emptyController:
            return "控制器地址不能为空（例如 127.0.0.1:9090）。"
        }
    }
}

struct SettingsValidator {
    struct Validated {
        let mixedPort: Int
        let controllerAddr: String
    }

    static func validate(portText: String, controllerText: String) throws -> Validated {
        let trimmedPort = portText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let port = Int(trimmedPort), (1...65535).contains(port) else {
            throw SettingsValidationError.invalidPort(trimmedPort)
        }
        let trimmedCtrl = controllerText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedCtrl.isEmpty else {
            throw SettingsValidationError.emptyController
        }
        return Validated(mixedPort: port, controllerAddr: trimmedCtrl)
    }
}

struct DiagnosticContext {
    let appVersion: String
    let daemonVersion: String
    let daemonMode: String
    let running: Bool
    let tunEnabled: Bool
    let tunInterfaceActive: Bool
    let tunDevice: String
    let systemProxy: Bool
    let tailscaleEnabled: Bool
    let tailscaleState: String
    let tailscaleSelfIP: String
    let activeProfileName: String?

    @MainActor
    static func from(appState: AppState) -> DiagnosticContext {
        let info = Bundle.main.infoDictionary
        let shortVer = (info?["CFBundleShortVersionString"] as? String) ?? "dev"
        let build = (info?["CFBundleVersion"] as? String) ?? "0"
        let st = appState.status
        return DiagnosticContext(
            appVersion: "\(shortVer) (\(build))",
            daemonVersion: st.daemonVersion.isEmpty ? "unknown" : st.daemonVersion,
            daemonMode: st.mode,
            running: st.running,
            tunEnabled: st.settings.tunEnabled,
            tunInterfaceActive: st.tunInterfaceActive,
            tunDevice: st.tunDevice,
            systemProxy: st.settings.systemProxy,
            tailscaleEnabled: st.settings.tailscale.enabled,
            tailscaleState: st.tailscale.state,
            tailscaleSelfIP: st.tailscale.tailscaleIp,
            activeProfileName: st.effectiveActiveProfiles.isEmpty ? nil : st.effectiveActiveProfiles.map(\.name).joined(separator: " + ")
        )
    }
}

enum LogExporter {
    private static let fileNameFormatter: DateFormatter = {
        let df = DateFormatter()
        df.locale = Locale(identifier: "en_US_POSIX")
        df.dateFormat = "yyyyMMdd-HHmmss"
        return df
    }()

    private static let lineTimeFormatter: DateFormatter = {
        let df = DateFormatter()
        df.locale = Locale(identifier: "en_US_POSIX")
        df.dateFormat = "yyyy-MM-dd HH:mm:ss"
        return df
    }()

    private static let formatterLock = NSLock()

    static func defaultFilename(date: Date = Date()) -> String {
        formatterLock.lock()
        let stamp = fileNameFormatter.string(from: date)
        formatterLock.unlock()
        return "egresscope-logs-\(stamp).log"
    }

    static func defaultExportDirectory() -> URL {
        let fm = FileManager.default
        if let downloads = fm.urls(for: .downloadsDirectory, in: .userDomainMask).first,
           fm.fileExists(atPath: downloads.path) {
            return downloads
        }
        if let desktop = fm.urls(for: .desktopDirectory, in: .userDomainMask).first,
           fm.fileExists(atPath: desktop.path) {
            return desktop
        }
        return fm.homeDirectoryForCurrentUser
    }

    /// Redacts URL userinfo and query strings (tokens/keys) from log lines before export.
    static func redactSecrets(_ text: String) -> String {
        guard text.contains("://") else { return text }
        guard let regex = try? NSRegularExpression(pattern: #"https?://[^\s"'<>]+"#, options: []) else {
            return text
        }
        let nsText = text as NSString
        let matches = regex.matches(in: text, options: [], range: NSRange(location: 0, length: nsText.length))
        guard !matches.isEmpty else { return text }

        var result = text
        for match in matches.reversed() {
            guard let range = Range(match.range, in: result) else { continue }
            let rawURL = String(result[range])
            guard var comps = URLComponents(string: rawURL), let host = comps.host, !host.isEmpty else { continue }
            let hasSensitive = comps.user != nil || comps.password != nil || (comps.query != nil && !(comps.query ?? "").isEmpty)
            guard hasSensitive else { continue }
            comps.user = nil
            comps.password = nil
            if comps.query != nil {
                comps.query = "redacted"
            }
            if let sanitized = comps.string {
                result.replaceSubrange(range, with: sanitized)
            }
        }
        return result
    }

    static func format(
        entries: [LogEntry],
        context: DiagnosticContext,
        filterSummary: String? = nil,
        exportedAt: Date = Date()
    ) -> String {
        formatterLock.lock()
        let exportedStamp = lineTimeFormatter.string(from: exportedAt)
        formatterLock.unlock()

        var lines: [String] = [
            "# Egresscope Diagnostic Log Export",
            "# Exported At: \(exportedStamp)",
            "# App Version: \(context.appVersion)",
            "# Daemon Version: \(context.daemonVersion) (mode=\(context.daemonMode), running=\(context.running))",
            "# Network: systemProxy=\(context.systemProxy), tunEnabled=\(context.tunEnabled), tunActive=\(context.tunInterfaceActive), tunDevice=\(context.tunDevice.isEmpty ? "-" : context.tunDevice)",
            "# Tailscale: enabled=\(context.tailscaleEnabled), state=\(context.tailscaleState.isEmpty ? "-" : context.tailscaleState), selfIP=\(context.tailscaleSelfIP.isEmpty ? "-" : context.tailscaleSelfIP)",
            "# Active Profile: \(context.activeProfileName ?? "-")",
            "# Entries: \(entries.count)" + (filterSummary.map { " (filter: \($0))" } ?? ""),
            String(repeating: "-", count: 72),
        ]

        formatterLock.lock()
        for entry in entries {
            let ts = lineTimeFormatter.string(from: entry.timestamp)
            let safeMsg = redactSecrets(entry.message)
            lines.append("\(ts) [\(entry.level.uppercased())] [\(entry.source)] \(safeMsg)")
        }
        formatterLock.unlock()

        return lines.joined(separator: "\n") + "\n"
    }

    static func write(content: String, to url: URL) throws {
        try content.write(to: url, atomically: true, encoding: .utf8)
    }
}
