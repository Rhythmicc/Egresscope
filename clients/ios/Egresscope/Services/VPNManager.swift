import Foundation
import NetworkExtension

struct ExtensionRuntimeMessage: Decodable {
    let ipcAddr: String
    let ipcToken: String
    let mode: String?
    let version: String?
}

/// Manages the iOS NETunnelProviderManager profile and observes VPN tunnel lifecycle transitions.
@MainActor
final class VPNManager: ObservableObject {
    @Published private(set) var status: NEVPNStatus = .disconnected
    @Published private(set) var lastError: String?

    private var manager: NETunnelProviderManager?
    private var statusObserver: NSObjectProtocol?
    var onStatusChange: ((NEVPNStatus) -> Void)?

    init() {
        statusObserver = NotificationCenter.default.addObserver(
            forName: .NEVPNStatusDidChange,
            object: nil,
            queue: .main
        ) { [weak self] note in
            guard let self,
                  let conn = note.object as? NEVPNConnection else { return }
            Task { @MainActor in
                if self.manager == nil || conn === self.manager?.connection {
                    self.status = conn.status
                    self.onStatusChange?(conn.status)
                }
            }
        }
    }

    deinit {
        if let statusObserver {
            NotificationCenter.default.removeObserver(statusObserver)
        }
    }

    var isConnected: Bool {
        status == .connected
    }

    var isBusy: Bool {
        status == .connecting || status == .disconnecting || status == .reasserting
    }

    var statusLabel: String {
        switch status {
        case .connected: return "已连接"
        case .connecting: return "正在连接…"
        case .reasserting: return "正在重连…"
        case .disconnecting: return "正在断开…"
        case .disconnected: return "未连接"
        case .invalid: return "未配置 VPN"
        @unknown default: return "未知状态"
        }
    }

    func loadManager() async {
        do {
            let managers = try await NETunnelProviderManager.loadAllFromPreferences()
            if let existing = managers.first(where: { mgr in
                guard let proto = mgr.protocolConfiguration as? NETunnelProviderProtocol else { return false }
                return proto.providerBundleIdentifier == AppGroupConfig.extensionBundleID
            }) ?? managers.first {
                self.manager = existing
                self.status = existing.connection.status
            } else {
                self.status = .disconnected
            }
            self.lastError = nil
        } catch {
            self.lastError = "读取系统 VPN 配置失败：\(error.localizedDescription)"
        }
    }

    func ensureConfiguredManager() async throws -> NETunnelProviderManager {
        if let existing = manager {
            try await existing.loadFromPreferences()
            if !existing.isEnabled {
                existing.isEnabled = true
                try await existing.saveToPreferences()
                try await existing.loadFromPreferences()
            }
            return existing
        }

        let managers = try await NETunnelProviderManager.loadAllFromPreferences()
        let mgr = managers.first ?? NETunnelProviderManager()
        let proto = (mgr.protocolConfiguration as? NETunnelProviderProtocol) ?? NETunnelProviderProtocol()
        proto.providerBundleIdentifier = AppGroupConfig.extensionBundleID
        proto.serverAddress = "Egresscope"
        proto.providerConfiguration = [
            "appGroup": AppGroupConfig.appGroupID
        ]
        mgr.protocolConfiguration = proto
        mgr.localizedDescription = "Egresscope"
        mgr.isEnabled = true

        try await mgr.saveToPreferences()
        try await mgr.loadFromPreferences()
        self.manager = mgr
        self.status = mgr.connection.status
        return mgr
    }

    func startTunnel() async throws {
        lastError = nil
        let mgr = try await ensureConfiguredManager()
        try mgr.connection.startVPNTunnel()
        status = mgr.connection.status
    }

    func stopTunnel() {
        manager?.connection.stopVPNTunnel()
    }

    /// Queries the running PacketTunnelProvider for its loopback IPC address and bearer token.
    func queryExtensionRuntime() async -> ExtensionRuntimeMessage? {
        guard let session = manager?.connection as? NETunnelProviderSession,
              session.status == .connected else {
            return nil
        }
        return await withCheckedContinuation { cont in
            do {
                try session.sendProviderMessage(Data("runtime".utf8)) { data in
                    guard let data,
                          let parsed = try? JSONDecoder().decode(ExtensionRuntimeMessage.self, from: data) else {
                        cont.resume(returning: nil)
                        return
                    }
                    cont.resume(returning: parsed)
                }
            } catch {
                cont.resume(returning: nil)
            }
        }
    }
}
