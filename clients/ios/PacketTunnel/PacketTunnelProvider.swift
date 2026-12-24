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

    private func readTailscaleOnlyRoutes() -> (tailscaleOnly: Bool, extraIPv4: [NEIPv4Route], matchDomains: [String]) {
        let stateURL = AppGroupConfig.dataDirURL.appendingPathComponent("state.json")
        guard let data = try? Data(contentsOf: stateURL),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return (false, [], [])
        }
        let activeIDs = (obj["activeProfileIds"] as? [String])?.filter { !$0.isEmpty } ?? []
        let legacyID = (obj["activeProfileId"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let hasActiveProfile = !activeIDs.isEmpty || !legacyID.isEmpty
        guard let settings = obj["settings"] as? [String: Any],
              let ts = settings["tailscale"] as? [String: Any],
              (ts["enabled"] as? Bool) == true else {
            return (false, [], [])
        }
        let proxyEnabled = (settings["proxyEnabled"] as? Bool) ?? hasActiveProfile
        guard !(proxyEnabled && hasActiveProfile) else {
            return (false, [], [])
        }
        var routes: [NEIPv4Route] = []
        var domains: [String] = ["ts.net"]
        if let extras = ts["extraRoutes"] as? [String] {
            for raw in extras {
                let item = raw.trimmingCharacters(in: .whitespacesAndNewlines)
                if item.isEmpty { continue }
                let parts = item.split(separator: "/")
                let host = String(parts[0])
                if !host.contains(":"), let mask = ipv4SubnetMask(prefixLength: parts.count == 2 ? Int(parts[1]) : 32),
                   isValidIPv4(host) {
                    if parts.count == 2, let bits = Int(parts[1]), bits == 0 { continue }
                    routes.append(NEIPv4Route(destinationAddress: host, subnetMask: mask))
                } else if !host.contains(":"), !host.isEmpty {
                    let cleanDomain = host.trimmingCharacters(in: CharacterSet(charactersIn: "."))
                    if !domains.contains(cleanDomain) {
                        domains.append(cleanDomain)
                    }
                }
            }
        }
        return (true, routes, domains)
    }

    private func isValidIPv4(_ s: String) -> Bool {
        var addr = in_addr()
        return s.withCString { inet_pton(AF_INET, $0, &addr) == 1 }
    }

    private func ipv4SubnetMask(prefixLength: Int?) -> String? {
        guard let bits = prefixLength, (0...32).contains(bits) else { return nil }
        let mask: UInt32 = bits == 0 ? 0 : (~UInt32(0) << (32 - bits))
        return "\((mask >> 24) & 0xff).\((mask >> 16) & 0xff).\((mask >> 8) & 0xff).\(mask & 0xff)"
    }

    private func buildNetworkSettings() -> NEPacketTunnelNetworkSettings {
        let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "198.18.0.1")
        settings.mtu = 4096

        let scoped = readTailscaleOnlyRoutes()
        let ipv4 = NEIPv4Settings(addresses: ["198.18.0.1"], subnetMasks: ["255.255.0.0"])
        if scoped.tailscaleOnly {
            ipv4.includedRoutes = [
                NEIPv4Route(destinationAddress: "100.64.0.0", subnetMask: "255.192.0.0"),
                NEIPv4Route(destinationAddress: "100.100.100.100", subnetMask: "255.255.255.255"),
                NEIPv4Route(destinationAddress: "198.18.0.2", subnetMask: "255.255.255.255"),
            ] + scoped.extraIPv4
            settings.ipv4Settings = ipv4

            let ipv6 = NEIPv6Settings(addresses: ["fdfe:dcba:9876::1"], networkPrefixLengths: [126])
            ipv6.includedRoutes = [NEIPv6Route(destinationAddress: "fd7a:115c:a1e0::", networkPrefixLength: 48)]
            settings.ipv6Settings = ipv6

            let dns = NEDNSSettings(servers: ["198.18.0.2"])
            dns.matchDomains = scoped.matchDomains
            settings.dnsSettings = dns
        } else {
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
        }

        return settings
    }
}
