import Foundation

/// Resolves Bundle IDs, App Group shared storage, and runtime IPC metadata dynamically
/// so re-signing the IPA with any custom Apple Developer Team / Bundle ID works seamlessly.
enum AppGroupConfig {
    static let defaultIPCPort: Int = 19098

    /// Main application bundle ID (strips ".PacketTunnel" when called inside the Network Extension).
    static var mainBundleID: String {
        let raw = Bundle.main.bundleIdentifier ?? "com.egresscope.app"
        if raw.hasSuffix(".PacketTunnel") {
            return String(raw.dropLast(".PacketTunnel".count))
        }
        return raw
    }

    static var extensionBundleID: String {
        "\(mainBundleID).PacketTunnel"
    }

    static var appGroupID: String {
        if let configured = Bundle.main.object(forInfoDictionaryKey: "EgresscopeAppGroup") as? String {
            let trimmed = configured.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty && !trimmed.contains("$(") {
                return trimmed
            }
        }
        return "group.\(mainBundleID)"
    }

    /// True when the signed App Group container is accessible by both Main App and PacketTunnel Extension.
    static var hasSharedContainer: Bool {
        FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroupID) != nil
    }

    static var baseContainerURL: URL {
        if let shared = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroupID) {
            return shared
        }
        let fallback = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.temporaryDirectory
        return fallback.appendingPathComponent("Egresscope", isDirectory: true)
    }

    static var dataDirURL: URL {
        baseContainerURL.appendingPathComponent("data", isDirectory: true)
    }

    static var coreDirURL: URL {
        baseContainerURL.appendingPathComponent("core", isDirectory: true)
    }

    static var runtimeFileURL: URL {
        dataDirURL.appendingPathComponent("runtime.json")
    }

    static func ensureDirectories() {
        let fm = FileManager.default
        try? fm.createDirectory(at: dataDirURL, withIntermediateDirectories: true)
        try? fm.createDirectory(at: coreDirURL, withIntermediateDirectories: true)
    }

    /// Copies bundled geoip.metadb from the Main App bundle into the shared App Group core directory
    /// so the PacketTunnel Extension never needs to download it under the 50 MB memory cap.
    static func seedGeoIP(from bundle: Bundle = .main) {
        ensureDirectories()
        let dst = coreDirURL.appendingPathComponent("geoip.metadb")
        let fm = FileManager.default
        if let attrs = try? fm.attributesOfItem(atPath: dst.path),
           let size = attrs[.size] as? NSNumber,
           size.intValue > 1024 {
            return
        }
        guard let src = bundle.url(forResource: "geoip", withExtension: "metadb") else {
            return
        }
        try? fm.removeItem(at: dst)
        try? fm.copyItem(at: src, to: dst)
    }
}
