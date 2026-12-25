import Foundation
import NetworkExtension
import SwiftUI

/// Central UI state for the Egresscope iOS app.
/// Bridges standby Go daemon (when VPN is disconnected) and PacketTunnel Extension loopback API (when VPN is connected).
@MainActor
final class IOSAppState: ObservableObject {
    @Published var status: DaemonStatus = .empty
    @Published var proxies: [String: ProxyNode] = [:]
    @Published var smartStatus: SmartStatus = .empty
    @Published var profiles: [Profile] = []
    @Published var activeProfileID: String = ""
    @Published var activeProfileIds: [String] = []
    @Published var rulesWorkspace: RulesWorkspace = .empty
    @Published var logs: [LogEntry] = []

    @Published var vpnStatus: NEVPNStatus = .disconnected
    @Published var isTransitioningVPN: Bool = false
    @Published var isStandbyReady: Bool = false
    @Published var bannerError: String?
    @Published var bannerNotice: String?

    @Published var availableUpdate: ReleaseUpdateInfo?
    @Published var isCheckingUpdate: Bool = false

    let vpnManager = VPNManager()
    private let client = DaemonClient()
    private var pollTask: Task<Void, Never>?
    private var localStandbyActive: Bool = false
    private var booted: Bool = false

    init() {
        vpnManager.onStatusChange = { [weak self] newStatus in
            guard let self else { return }
            self.vpnStatus = newStatus
            Task { @MainActor in
                await self.handleVPNStatusTransition(newStatus)
            }
        }
    }

    var isConnected: Bool {
        vpnStatus == .connected
    }

    var hasActiveProfile: Bool {
        !activeProfileIds.isEmpty || !activeProfileID.isEmpty || !profiles.isEmpty
    }

    func isProfileActive(_ id: String) -> Bool {
        if !activeProfileIds.isEmpty {
            return activeProfileIds.contains(id)
        }
        return !activeProfileID.isEmpty && activeProfileID == id
    }

    var activeProfiles: [Profile] {
        let ids = activeProfileIds.isEmpty ? (activeProfileID.isEmpty ? [] : [activeProfileID]) : activeProfileIds
        let byId = Dictionary(uniqueKeysWithValues: profiles.map { ($0.id, $0) })
        let resolved = ids.compactMap { byId[$0] }
        return resolved.isEmpty ? status.effectiveActiveProfiles : resolved
    }

    var activeProfile: Profile? {
        activeProfiles.first ?? profiles.first
    }

    var activeProfileSummaryTitle: String {
        let list = activeProfiles
        if list.isEmpty { return "尚未导入订阅" }
        if list.count == 1 { return list[0].name }
        let total = list.reduce(0) { $0 + $1.nodeCount }
        return "混合池 · \(list.count) 个订阅 · \(total) 节点"
    }

    var primaryEgressName: String {
        if let g = smartStatus.groups.first(where: { !$0.activeBest.isEmpty }) {
            return g.activeBest
        }
        if let sel = proxies["🚀 节点选择"]?.now, !sel.isEmpty {
            return sel
        }
        if let global = proxies["GLOBAL"]?.now, !global.isEmpty {
            return global
        }
        return "—"
    }

    var primaryAnchorCity: String {
        smartStatus.groups.first(where: { !$0.activeCity.isEmpty })?.activeCity ?? ""
    }

    func bootstrap() async {
        guard !booted else { return }
        booted = true

        AppGroupConfig.seedGeoIP()
        await vpnManager.loadManager()
        vpnStatus = vpnManager.status

        if vpnStatus == .connected {
            await connectClientToExtension()
        } else {
            startStandbyDaemon()
        }

        await refreshAll()
        startPollingLoop()
    }

    func onSceneActive() {
        Task {
            await vpnManager.loadManager()
            vpnStatus = vpnManager.status
            if vpnStatus == .connected {
                await connectClientToExtension()
            } else if !localStandbyActive {
                startStandbyDaemon()
            }
            await refreshAll()
        }
    }

    // MARK: - VPN Lifecycle

    func toggleVPN() async {
        bannerError = nil
        if isConnected || vpnStatus == .connecting || vpnStatus == .reasserting {
            isTransitioningVPN = true
            vpnManager.stopTunnel()
            return
        }

        if profiles.isEmpty && !status.settings.tailscale.enabled {
            bannerError = "请先在「订阅」页导入订阅链接，或在「组网」页启用 Tailscale 后再连接。"
            return
        }

        isTransitioningVPN = true
        // Stop standby daemon before starting PacketTunnel so both processes never share state.json/port simultaneously.
        stopStandbyDaemon()
        do {
            try await vpnManager.startTunnel()
        } catch {
            isTransitioningVPN = false
            bannerError = "启动 VPN 隧道失败：\(error.localizedDescription)"
            startStandbyDaemon()
            await refreshAll()
        }
    }

    private func handleVPNStatusTransition(_ newStatus: NEVPNStatus) async {
        switch newStatus {
        case .connected:
            isTransitioningVPN = false
            stopStandbyDaemon()
            await connectClientToExtension()
            await refreshAll()
        case .disconnected, .invalid:
            isTransitioningVPN = false
            client.reset()
            startStandbyDaemon()
            await refreshAll()
        case .connecting, .reasserting, .disconnecting:
            isTransitioningVPN = true
        @unknown default:
            isTransitioningVPN = false
        }
    }

    private func startStandbyDaemon() {
        guard !localStandbyActive else { return }
        AppGroupConfig.ensureDirectories()
        do {
            let res = try CoreBridge.startDaemon(
                dataDir: AppGroupConfig.dataDirURL.path,
                coreDir: AppGroupConfig.coreDirURL.path,
                ipcPort: AppGroupConfig.defaultIPCPort,
                isExtension: false
            )
            if let port = res.port, let token = res.token {
                client.configure(ipcAddr: "127.0.0.1:\(port)", token: token)
                localStandbyActive = true
                isStandbyReady = true
            }
        } catch {
            bannerError = "本地内核初始化失败：\(error.localizedDescription)"
        }
    }

    private func stopStandbyDaemon() {
        guard localStandbyActive else { return }
        CoreBridge.stopDaemon()
        localStandbyActive = false
        client.reset()
    }

    private func connectClientToExtension() async {
        // Retry briefly while PacketTunnelProvider finishes starting Go HTTP IPC.
        for _ in 0..<15 {
            if let msg = await vpnManager.queryExtensionRuntime(), !msg.ipcToken.isEmpty {
                client.configure(ipcAddr: msg.ipcAddr, token: msg.ipcToken)
                isStandbyReady = true
                return
            }
            if let data = try? Data(contentsOf: AppGroupConfig.runtimeFileURL),
               let rt = try? DaemonClient.decodeRuntime(from: data),
               !rt.ipcToken.isEmpty {
                client.configure(ipcAddr: rt.ipcAddr, token: rt.ipcToken)
                isStandbyReady = true
                return
            }
            try? await Task.sleep(nanoseconds: 250_000_000)
        }
    }

    private func startPollingLoop() {
        pollTask?.cancel()
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 2_500_000_000)
                guard let self else { return }
                await self.refreshLight()
            }
        }
    }

    // MARK: - Refresh

    func refreshAll() async {
        await refreshStatus()
        await refreshProfiles()
        await refreshRules()
        await refreshProxies()
        await refreshSmartStatus()
    }

    func refreshLight() async {
        guard isStandbyReady else { return }
        await refreshStatus()
        if isConnected {
            await refreshSmartStatus()
        }
    }

    func refreshStatus() async {
        do {
            let next = try await client.getStatus()
            status = next
            activeProfileIds = next.activeProfileIds
            activeProfileID = next.activeProfileIds.first ?? ""
        } catch {
            // Silently ignore transient reconnect frames during tunnel handoff.
        }
    }

    func refreshProxies() async {
        do {
            proxies = try await client.getProxies()
        } catch {
            // Keep existing proxies when core is in standby.
        }
    }

    func refreshSmartStatus() async {
        do {
            smartStatus = try await client.getSmartStatus()
        } catch {
            // Keep cached smart snapshot.
        }
    }

    func refreshProfiles() async {
        do {
            let resp = try await client.getProfiles()
            profiles = resp.profiles
            activeProfileID = resp.activeProfileId
            activeProfileIds = resp.activeProfileIds
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func refreshRules() async {
        do {
            rulesWorkspace = try await client.getRules()
        } catch {
            // Ignore when standby is still warming up.
        }
    }

    func refreshLogs() async {
        do {
            logs = try await client.getLogs()
        } catch {
            bannerError = error.localizedDescription
        }
    }

    // MARK: - Actions

    func setRoutingMode(_ mode: String) async {
        var next = status.settings
        next.mode = mode
        do {
            status = try await client.updateSettings(next)
            bannerNotice = "已切换为\(modeLabel(mode))模式"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func setProxyEnabled(_ enabled: Bool) async {
        var next = status.settings
        next.proxyEnabled = enabled
        do {
            status = try await client.updateSettings(next)
            bannerNotice = enabled ? "已开启网络代理" : "已切换为仅 Tailscale 组网"
            if isConnected {
                vpnManager.stopTunnel()
                try? await Task.sleep(for: .milliseconds(500))
                try await vpnManager.startTunnel()
            }
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func selectProxy(group: String, target: String) async {
        do {
            try await client.selectProxy(group: group, target: target)
            await refreshProxies()
            await refreshSmartStatus()
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func testGroupDelay(group: String) async {
        do {
            _ = try await client.testGroupDelay(group: group)
            await refreshProxies()
            await refreshSmartStatus()
            bannerNotice = "\(group) 延迟测试完成"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func resetSmartRouting(group: String?) async {
        do {
            smartStatus = try await client.resetSmart(group: group)
            bannerNotice = group == nil ? "已重置全部智能选路学习数据" : "已重置 \(group!) 学习数据"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func addProfile(name: String, url: String) async -> Bool {
        do {
            _ = try await client.addProfile(name: name, url: url, activate: true)
            await refreshAll()
            bannerNotice = "订阅「\(name)」已导入并激活"
            return true
        } catch {
            bannerError = error.localizedDescription
            return false
        }
    }

    func addLocalYAMLProfile(name: String, yaml: String) async -> Bool {
        do {
            _ = try await client.addLocalYAMLProfile(name: name, yaml: yaml, activate: true)
            await refreshAll()
            bannerNotice = "配置「\(name)」已导入并激活"
            return true
        } catch {
            bannerError = error.localizedDescription
            return false
        }
    }

    func updateProfile(id: String) async {
        do {
            _ = try await client.updateProfile(id: id)
            await refreshAll()
            bannerNotice = "订阅已更新"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func activateProfile(id: String) async {
        do {
            let next = try await client.activateProfile(id: id)
            status = next
            activeProfileIds = next.activeProfileIds
            activeProfileID = next.activeProfileIds.first ?? ""
            await refreshAll()
            bannerNotice = "已切换订阅"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func toggleProfile(id: String, enabled: Bool) async {
        do {
            let next = try await client.toggleProfile(id: id, enabled: enabled)
            status = next
            activeProfileIds = next.activeProfileIds
            activeProfileID = next.activeProfileIds.first ?? ""
            await refreshAll()
            if enabled {
                bannerNotice = next.activeProfileIds.count >= 2 ? "已加入混合节点池（共 \(next.activeProfileIds.count) 个订阅）" : "已启用订阅"
            } else {
                bannerNotice = "已移出节点池"
            }
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func deleteProfile(id: String) async {
        do {
            let resp = try await client.deleteProfile(id: id)
            profiles = resp.profiles
            activeProfileID = resp.activeProfileId
            activeProfileIds = resp.activeProfileIds
            bannerNotice = "已删除订阅"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func addCustomRule(content: String, placement: String, note: String) async -> Bool {
        do {
            rulesWorkspace = try await client.addCustomRule(content: content, placement: placement, note: note)
            bannerNotice = "已添加自定义规则"
            return true
        } catch {
            bannerError = error.localizedDescription
            return false
        }
    }

    func toggleCustomRule(_ rule: CustomRuleItem) async {
        do {
            rulesWorkspace = try await client.updateCustomRule(id: rule.id, enabled: !rule.enabled)
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func deleteCustomRule(id: String) async {
        do {
            rulesWorkspace = try await client.deleteCustomRule(id: id)
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func toggleRuleSet(_ item: RuleSetItem) async {
        do {
            rulesWorkspace = try await client.updateRuleSet(id: item.id, enabled: !item.enabled)
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func updateRuleSetPolicy(_ item: RuleSetItem, policy: String) async {
        do {
            rulesWorkspace = try await client.updateRuleSet(id: item.id, policy: policy)
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func refreshRuleSets() async {
        do {
            let count = try await client.refreshRuleSets()
            await refreshRules()
            bannerNotice = "已刷新 \(count) 个规则集"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    // MARK: - Tailscale / Headscale

    func saveTailscale(_ payload: TailscaleUpdateRequest) async {
        do {
            status = try await client.updateTailscale(payload)
            bannerNotice = payload.enabled ? "已保存 Tailscale 配置" : "已关闭内置 Tailscale"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func requestTailscaleLoginURL() async -> URL? {
        do {
            status = try await client.requestTailscaleLogin()
            let auth = status.tailscale.authUrl
            if !auth.isEmpty, let url = URL(string: auth) {
                return url
            }
            bannerNotice = "暂未返回认证链接，请先确认已连接 VPN 且启用了内置 Tailscale"
            return nil
        } catch {
            bannerError = error.localizedDescription
            return nil
        }
    }

    func logoutTailscale() async {
        do {
            status = try await client.logoutTailscale()
            bannerNotice = "已退出 Tailscale 登录"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func setTailscaleExitNode(_ exitNode: String) async {
        do {
            status = try await client.setTailscaleExitNode(exitNode)
            bannerNotice = exitNode.isEmpty ? "已取消 Tailscale 出口节点" : "已更新 Tailscale 出口节点"
        } catch {
            bannerError = error.localizedDescription
        }
    }

    func pingPeer(_ addr: String) async -> String {
        do {
            let res = try await client.pingTailscalePeer(addr)
            if !res.error.isEmpty {
                return "失败: \(res.error)"
            }
            let via = res.path == "direct" ? "直连" : (res.via.isEmpty ? res.path : res.via)
            return String(format: "%.1f ms · %@", res.latencyMs, via)
        } catch {
            return "失败: \(error.localizedDescription)"
        }
    }

    // MARK: - Updates

    func checkForUpdates(silent: Bool = false) async {
        isCheckingUpdate = true
        defer { isCheckingUpdate = false }
        do {
            let found = try await UpdateChecker.checkForUpdate()
            availableUpdate = found
            if found == nil && !silent {
                bannerNotice = "当前已是最新版本 v\(UpdateChecker.currentVersion)"
            }
        } catch {
            if !silent {
                bannerError = error.localizedDescription
            }
        }
    }

    private func modeLabel(_ mode: String) -> String {
        switch mode.lowercased() {
        case "global": return "全局"
        case "direct": return "直连"
        default: return "规则"
        }
    }
}
