import Darwin
import Foundation
import NetworkExtension

final class PacketTunnelProvider: NEPacketTunnelProvider {
    private var tunBridge: TunnelDescriptorBridge?
    private var attachedFD: Int32 = -1
    private var activePort: Int = AppGroupConfig.defaultIPCPort
    private var activeToken: String = ""

    override func startTunnel(options: [String: NSObject]?, completionHandler: @escaping (Error?) -> Void) {
        AppGroupConfig.ensureDirectories()

        let settings = buildNetworkSettings()
        setTunnelNetworkSettings(settings) { [weak self] settingsError in
            guard let self else {
                completionHandler(settingsError)
                return
            }
            if let settingsError {
                completionHandler(settingsError)
                return
            }

            do {
                let started = try CoreBridge.startDaemon(
                    dataDir: AppGroupConfig.dataDirURL.path,
                    coreDir: AppGroupConfig.coreDirURL.path,
                    ipcPort: AppGroupConfig.defaultIPCPort,
                    isExtension: true
                )
                self.activePort = started.port ?? AppGroupConfig.defaultIPCPort
                self.activeToken = started.token ?? ""

                let bridge = TunnelDescriptorBridge()
                guard let fd = bridge.acquireDescriptor(for: self.packetFlow) else {
                    CoreBridge.stopDaemon()
                    completionHandler(CoreBridgeError.failed("无法获取 iOS utun 文件描述符"))
                    return
                }
                self.tunBridge = bridge
                self.attachedFD = fd

                try CoreBridge.attachVpnFd(fd)
                // CoreBridge.attachVpnFd duplicates the descriptor inside Go; close our temporary copy.
                close(fd)
                self.attachedFD = -1

                completionHandler(nil)
            } catch {
                self.teardownCore()
                completionHandler(error)
            }
        }
    }

    override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        teardownCore()
        completionHandler()
    }

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)?) {
        guard let completionHandler else { return }
        let payload: [String: Any] = [
            "ipcAddr": "127.0.0.1:\(activePort)",
            "ipcToken": activeToken,
            "mode": "ios-extension",
            "version": CoreBridge.version,
        ]
        let data = try? JSONSerialization.data(withJSONObject: payload)
        completionHandler(data)
    }

    private func teardownCore() {
        CoreBridge.detachVpnFd()
        if attachedFD >= 0 {
            close(attachedFD)
            attachedFD = -1
        }
        tunBridge?.stop()
        tunBridge = nil
        CoreBridge.stopDaemon()
        activeToken = ""
    }

    private func buildNetworkSettings() -> NEPacketTunnelNetworkSettings {
        let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "198.18.0.1")
        settings.mtu = 4096

        let ipv4 = NEIPv4Settings(addresses: ["198.18.0.1"], subnetMasks: ["255.255.0.0"])
        ipv4.includedRoutes = [NEIPv4Route.default()]
        ipv4.excludedRoutes = [
            NEIPv4Route(destinationAddress: "127.0.0.0", subnetMask: "255.0.0.0"),
            NEIPv4Route(destinationAddress: "169.254.0.0", subnetMask: "255.255.0.0"),
            NEIPv4Route(destinationAddress: "224.0.0.0", subnetMask: "240.0.0.0"),
            NEIPv4Route(destinationAddress: "255.255.255.255", subnetMask: "255.255.255.255"),
        ]
        settings.ipv4Settings = ipv4

        let ipv6 = NEIPv6Settings(addresses: ["fdfe:dcba:9876::1"], networkPrefixLengths: [126])
        ipv6.includedRoutes = [NEIPv6Route.default()]
        settings.ipv6Settings = ipv6

        let dns = NEDNSSettings(servers: ["198.18.0.2"])
        dns.matchDomains = [""]
        settings.dnsSettings = dns

        return settings
    }
}
