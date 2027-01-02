import AppKit
import Darwin
import Foundation
import SwiftUI

enum ServiceBinaryVerifier {
    static let installedDaemonURL = URL(fileURLWithPath: "/Library/Application Support/Egresscope/egresscoped")

    /// Returns true when both binaries exist as distinct readable files and their SHA-256 digests differ.
    static func binaryDiffers(bundledURL: URL, installedURL: URL = installedDaemonURL) -> Bool {
        let fm = FileManager.default
        let bundledPath = bundledURL.standardizedFileURL.path
        let installedPath = installedURL.standardizedFileURL.path
        guard bundledPath != installedPath,
              fm.isReadableFile(atPath: bundledPath),
              fm.isReadableFile(atPath: installedPath) else {
            return false
        }
        if let bundledAttrs = try? fm.attributesOfItem(atPath: bundledPath),
           let installedAttrs = try? fm.attributesOfItem(atPath: installedPath),
           let bundledSize = bundledAttrs[.size] as? NSNumber,
           let installedSize = installedAttrs[.size] as? NSNumber,
           bundledSize.int64Value != installedSize.int64Value {
            return true
        }
        guard let bundledHash = try? AppUpdater.sha256Hex(ofFileAt: bundledURL),
              let installedHash = try? AppUpdater.sha256Hex(ofFileAt: installedURL) else {
            return false
        }
        return bundledHash != installedHash
    }
}

@MainActor
final class MenuBarSpeedStore: ObservableObject {
    @Published private(set) var up: Int64 = 0
    @Published private(set) var down: Int64 = 0

    func apply(up: Int64, down: Int64) {
        if self.up != up { self.up = up }
        if self.down != down { self.down = down }
    }
}

@MainActor
final class TelemetryStore: ObservableObject {
    @Published var traffic: TrafficSample = TrafficSample(up: 0, down: 0, timestamp: Date())
    @Published var trafficHistory: [TrafficSample] = []
    @Published var memory: Int64 = 0
    @Published var uploadTotal: Int64 = 0
    @Published var downloadTotal: Int64 = 0
    @Published var activeConnections: Int = 0

    func apply(from status: DaemonStatus) {
        if traffic != status.traffic { traffic = status.traffic }
        if trafficHistory != status.trafficHistory { trafficHistory = status.trafficHistory }
        if memory != status.memory { memory = status.memory }
        if uploadTotal != status.uploadTotal { uploadTotal = status.uploadTotal }
        if downloadTotal != status.downloadTotal { downloadTotal = status.downloadTotal }
        if activeConnections != status.activeConnections { activeConnections = status.activeConnections }
    }
}

@MainActor
final class AppState: ObservableObject {
    @Published var selectedTab: SidebarTab = .overview
    @Published var connected: Bool = false
    @Published var status: DaemonStatus = .empty
    @Published var profiles: [Profile] = []
    @Published var activeProfileId: String = ""
    @Published var activeProfileIds: [String] = []
    @Published var proxies: [String: ProxyNode] = [:]
    @Published private(set) var sortedProxyGroups: [ProxyNode] = []
    @Published var groupDelays: [String: Int] = [:]
    @Published var connections: ConnectionsSnapshot = ConnectionsSnapshot(downloadTotal: 0, uploadTotal: 0, memory: 0, connections: [])
    @Published var connectionRates: [String: ConnectionRateSample] = [:]
    @Published var logs: [LogEntry] = []
    @Published var rulesWorkspace: RulesWorkspace = .empty
    @Published var smartStatus: SmartStatus = .empty
    @Published var gatewayDevices: GatewayDevicesSnapshot = .empty
    @Published var routeTraceResult: RouteTraceResult?
    @Published var tracingRoute: Bool = false
    @Published var connectionFilterSeed: String = ""

    @Published var busyMessage: String?
    @Published var errorBanner: String?
    @Published var toastMessage: String?
    @Published var activeToast: ToastPayload?
    @Published var showServiceInstallPrompt: Bool = false
    @Published var testingLatencyGroup: String?
    @Published var updatingGeoIP: Bool = false
    @Published var appMemoryBytes: Int64 = 0
    @Published var probingServices: Bool = false
    @Published var refreshingEgress: Bool = false
    @Published var switchingExitNode: Bool = false
    @Published var refreshingRuleSets: Bool = false
    @Published var updateState: AppUpdateState = AppUpdateState()
    @Published var coreUpdateState: CoreUpdateState = CoreUpdateState()
    @Published var serviceBinaryMismatch: Bool = false
    @Published var agentIntegrationInstalled: Bool = false
    @Published var installingAgentIntegration: Bool = false

    let telemetry = TelemetryStore()
    let menuBarSpeed = MenuBarSpeedStore()
    let client = DaemonClient()
    let dataDir: String
    let ipcPort: Int

    @Published private(set) var isMenuBarOpen: Bool = false

    private var spawnedDaemon: Process?
    private var pollingTask: Task<Void, Never>?
    private var toastDismissTask: Task<Void, Never>?
    private var serviceBinaryCheckTask: Task<Void, Never>?
    private var lastVerifiedServiceKey: String?
    private var activeDownloadHandle: UpdateDownloadHandle?
    private var activeCoreDownloadHandle: UpdateDownloadHandle?
    private var bootstrapping: Bool = false
    private let previewMode: Bool
    private var previewBundledBaseline: CoreBundledBaseline?
    private var isMenuBarVisible: Bool = false
    private var latestStatusSnapshot: DaemonStatus = .empty
    private var prevConnectionTotals: [String: (up: Int64, down: Int64)] = [:]
    private var prevConnectionsSampleAt: Date?

    init() {
        let env = ProcessInfo.processInfo.environment
        let home = FileManager.default.homeDirectoryForCurrentUser
        if let customDir = env["EGRESSCOPE_DATA_DIR"], !customDir.isEmpty {
            self.dataDir = customDir
        } else {
            self.dataDir = home.appendingPathComponent("Library/Application Support/Egresscope").path
        }
        if let customPort = env["EGRESSCOPE_IPC_PORT"].flatMap(Int.init), (1...65535).contains(customPort) {
            self.ipcPort = customPort
        } else {
            self.ipcPort = 19098
        }
        self.previewMode = false

        NotificationCenter.default.addObserver(
            forName: NSApplication.willTerminateNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.cleanupOnAppExit()
            }
        }
        NotificationCenter.default.addObserver(
            forName: NSApplication.didBecomeActiveNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor [weak self] in
                guard let self, !self.previewMode, self.connected else { return }
                self.telemetry.apply(from: self.latestStatusSnapshot)
                await self.pollTick(tick: 0)
                self.scheduleServiceBinaryCheck(force: true)
            }
        }
    }

    init(
        previewTab: SidebarTab = .overview,
        connected: Bool = true,
        status: DaemonStatus,
        profiles: [Profile] = [],
        activeProfileId: String = "",
        activeProfileIds: [String]? = nil,
        proxies: [String: ProxyNode] = [:],
        groupDelays: [String: Int] = [:],
        connections: ConnectionsSnapshot = ConnectionsSnapshot(downloadTotal: 0, uploadTotal: 0, memory: 0, connections: []),
        connectionRates: [String: ConnectionRateSample] = [:],
        logs: [LogEntry] = [],
        rulesWorkspace: RulesWorkspace = .empty,
        errorBanner: String? = nil,
        appMemoryBytes: Int64 = 96 * 1024 * 1024,
        bundledBaseline: CoreBundledBaseline? = nil
    ) {
        self.dataDir = "/tmp/egresscope-preview"
        self.ipcPort = 19098
        self.previewMode = true
        self.previewBundledBaseline = bundledBaseline
        self.selectedTab = previewTab
        self.connected = connected
        self.status = status
        self.profiles = profiles
        self.activeProfileId = activeProfileId
        self.activeProfileIds = activeProfileIds ?? (activeProfileId.isEmpty ? [] : [activeProfileId])
        self.proxies = proxies
        self.groupDelays = groupDelays
        self.connections = connections
        self.connectionRates = connectionRates
        self.logs = logs
        self.rulesWorkspace = rulesWorkspace
        self.errorBanner = errorBanner
        self.appMemoryBytes = appMemoryBytes
        self.latestStatusSnapshot = status
        self.menuBarSpeed.apply(up: status.traffic.up, down: status.traffic.down)
        self.telemetry.apply(from: status)
        self.rebuildSortedProxyGroups()
    }

    var primarySelectorGroup: ProxyNode? {
        let selectors = sortedProxyGroups.filter { $0.type == "Selector" && $0.name != "GLOBAL" && $0.isGroup }
        if let main = selectors.first(where: { $0.name == "🚀 节点选择" }) {
            return main
        }
        if let preferred = selectors.first(where: {
            $0.name.localizedCaseInsensitiveContains("proxy")
            || $0.name.contains("选择")
            || $0.name.contains("节点")
        }) {
            return preferred
        }
        return selectors.first ?? proxies["GLOBAL"]
    }

    var activeSelectedNodeName: String? {
        if status.settings.mode == "global" {
            return proxies["GLOBAL"]?.now
        }
        return primarySelectorGroup?.now
    }

    var activeSelectedNodeDelay: Int? {
        guard let node = activeSelectedNodeName else { return nil }
        return groupDelays[node] ?? proxies[node]?.latestDelay
    }

    var activeNodeUnreachable: Bool {
        guard status.running, let delay = activeSelectedNodeDelay else { return false }
        return delay <= 0
    }

    var activeConnectionCount: Int {
        max(telemetry.activeConnections, connections.connections.count)
    }

    func setMenuBarVisible(_ visible: Bool) {
        isMenuBarVisible = visible
        if isMenuBarOpen != visible {
            isMenuBarOpen = visible
        }
        if visible {
            telemetry.apply(from: latestStatusSnapshot)
            if !previewMode && connected {
                Task { await pollTick(tick: 0) }
            }
        }
    }

    private func rebuildSortedProxyGroups() {
        let allowedTypes: Set<String> = ["Selector", "Smart", "URLTest", "Fallback", "LoadBalance"]
        let global = proxies["GLOBAL"]
        let named = proxies.values
            .filter { $0.name != "GLOBAL" && allowedTypes.contains($0.type) && $0.isGroup }
            .sorted { Self.groupSortKey($0) < Self.groupSortKey($1) }
        let next: [ProxyNode]
        if let global, status.settings.mode == "global" || named.isEmpty {
            next = [global] + named
        } else {
            next = named
        }
        if sortedProxyGroups != next {
            sortedProxyGroups = next
        }
    }

    private static let regionOrder: [String] = [
        "🇺🇸 美国", "🇯🇵 日本", "🇭🇰 香港", "🇸🇬 新加坡", "🇬🇧 英国", "🇨🇳 台湾",
        "🇩🇪 德国", "🇰🇷 韩国", "🇫🇷 法国", "🇨🇦 加拿大", "🇦🇺 澳大利亚", "🇳🇱 荷兰"
    ]

    private static let serviceOrder: [String] = [
        "💬 Ai平台", "🐙 GitHub", "🔍 谷歌服务", "🎵 TikTok", "📹 油管视频",
        "🎥 奈飞视频", "🎬 Disney+", "🎞️ HBO", "📺 巴哈姆特", "🌍 国外媒体",
        "📲 电报信息", "🎓 学术资源", "🪙 加密货币", "🎮 游戏平台",
        "📺 哔哩哔哩", "🌏 国内媒体", "🍎 苹果服务", "Ⓜ️ 微软服务",
        "📢 谷歌FCM"
    ]

    private static let utilityOrder: [String] = [
        "🎯 全球直连", "🛑 全球拦截", "🍃 应用净化", "🐟 漏网之鱼"
    ]

    private static func groupSortKey(_ node: ProxyNode) -> (Int, Int, String) {
        let name = node.name
        if name == "🚀 节点选择" { return (0, 0, name) }
        if name == "🔧 手动切换" { return (0, 1, name) }
        if name == "🌐 Tailscale" { return (0, 2, name) }
        if name.hasSuffix("智能") || name.hasSuffix("最佳") || name.hasSuffix("均衡")
            || node.type == "Smart" || node.type == "URLTest" || node.type == "LoadBalance" || node.type == "Fallback" {
            let base = name
                .replacingOccurrences(of: "智能", with: "")
                .replacingOccurrences(of: "最佳", with: "")
                .replacingOccurrences(of: "均衡", with: "")
            let regRank = regionRank(base)
            let subRank: Int
            if name.hasSuffix("智能") || node.type == "Smart" {
                subRank = 0
            } else if name.hasSuffix("最佳") || node.type == "URLTest" {
                subRank = 1
            } else {
                subRank = 2
            }
            return (4, regRank * 3 + subRank, name)
        }
        if let idx = serviceOrder.firstIndex(of: name) {
            return (2, idx, name)
        }
        if let idx = utilityOrder.firstIndex(of: name) {
            return (3, idx, name)
        }
        return (1, regionRank(name), name)
    }

    private static func regionRank(_ name: String) -> Int {
        if let idx = regionOrder.firstIndex(of: name) {
            return idx
        }
        if name == "🌐 其他" {
            return 10_000
        }
        return 5_000
    }

    func isProfileActive(_ id: String) -> Bool {
        if !activeProfileIds.isEmpty {
            return activeProfileIds.contains(id)
        }
        return !activeProfileId.isEmpty && activeProfileId == id
    }

    var activeProfiles: [Profile] {
        let ids = activeProfileIds.isEmpty ? (activeProfileId.isEmpty ? [] : [activeProfileId]) : activeProfileIds
        let byId = Dictionary(uniqueKeysWithValues: profiles.map { ($0.id, $0) })
        let resolved = ids.compactMap { byId[$0] }
        if !resolved.isEmpty { return resolved }
        return status.effectiveActiveProfiles
    }

    private func applyStatus(_ next: DaemonStatus) {
        latestStatusSnapshot = next
        menuBarSpeed.apply(up: next.traffic.up, down: next.traffic.down)
        if previewMode || isForegroundOrVisible {
            telemetry.apply(from: next)
        }
        let modeChanged = status.settings.mode != next.settings.mode
        if !Self.isStructurallyEqual(status, next) {
            status = next
            let nextIds = next.activeProfileIds
            if activeProfileIds != nextIds {
                activeProfileIds = nextIds
            }
            let nextFirst = nextIds.first ?? ""
            if activeProfileId != nextFirst {
                activeProfileId = nextFirst
            }
            if modeChanged {
                rebuildSortedProxyGroups()
            }
        }
        scheduleServiceBinaryCheck(force: false)
    }

    private static func isStructurallyEqual(_ lhs: DaemonStatus, _ rhs: DaemonStatus) -> Bool {
        lhs.running == rhs.running
            && lhs.proxyRunning == rhs.proxyRunning
            && lhs.mode == rhs.mode
            && lhs.privileged == rhs.privileged
            && lhs.serviceInstalled == rhs.serviceInstalled
            && lhs.serviceLoaded == rhs.serviceLoaded
            && lhs.daemonVersion == rhs.daemonVersion
            && lhs.daemonPid == rhs.daemonPid
            && lhs.corePid == rhs.corePid
            && lhs.coreVersion == rhs.coreVersion
            && lhs.lastError == rhs.lastError
            && lhs.settings == rhs.settings
            && lhs.activeProfile == rhs.activeProfile
            && lhs.activeProfileIds == rhs.activeProfileIds
            && lhs.activeProfiles == rhs.activeProfiles
            && lhs.sysproxyServices == rhs.sysproxyServices
            && lhs.tunInterfaceActive == rhs.tunInterfaceActive
            && lhs.tunDevice == rhs.tunDevice
            && lhs.tunScope == rhs.tunScope
            && lhs.externalTailscaleDetected == rhs.externalTailscaleDetected
            && lhs.externalTailscaleIface == rhs.externalTailscaleIface
            && lhs.geoip == rhs.geoip
            && lhs.coreStartedAt == rhs.coreStartedAt
            && lhs.lanIp == rhs.lanIp
            && lhs.tailscale == rhs.tailscale
            && lhs.rulesSummary == rhs.rulesSummary
            && lhs.egress == rhs.egress
            && lhs.services == rhs.services
    }

    private static func currentAppResidentMemory() -> Int64 {
        var info = mach_task_basic_info()
        var count = mach_msg_type_number_t(MemoryLayout<mach_task_basic_info>.size) / 4
        let kerr: kern_return_t = withUnsafeMutablePointer(to: &info) {
            $0.withMemoryRebound(to: integer_t.self, capacity: Int(count)) {
                task_info(mach_task_self_, task_flavor_t(MACH_TASK_BASIC_INFO), $0, &count)
            }
        }
        guard kerr == KERN_SUCCESS else { return 0 }
        return Int64(info.resident_size)
    }

    func start() {
        guard !previewMode, pollingTask == nil else { return }
        Task {
            await connectOrStartDaemon()
            startPollingLoop()
        }
        Task { [weak self] in
            try? await Task.sleep(for: .seconds(3))
            guard let self, self.autoCheckUpdates else { return }
            await self.checkForUpdates(silent: true)
        }
    }

    func cleanupOnAppExit() {
        pollingTask?.cancel()
        pollingTask = nil
        serviceBinaryCheckTask?.cancel()
        serviceBinaryCheckTask = nil
        activeDownloadHandle?.cancel()
        activeDownloadHandle = nil
        activeCoreDownloadHandle?.cancel()
        activeCoreDownloadHandle = nil
        if let proc = spawnedDaemon, proc.isRunning {
            proc.terminate()
        }
        spawnedDaemon = nil
    }

    func connectOrStartDaemon() async {
        guard !bootstrapping else { return }
        bootstrapping = true
        defer { bootstrapping = false }

        if await tryAttachRunningDaemon() {
            await refreshAll()
            return
        }

        do {
            try spawnUserDaemon()
            for _ in 0..<40 {
                try? await Task.sleep(for: .milliseconds(120))
                if await tryAttachRunningDaemon() {
                    await refreshAll()
                    errorBanner = nil
                    return
                }
            }
            errorBanner = "无法连接到后台守护进程（等待 runtime.json 超时）"
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    private func tryAttachRunningDaemon() async -> Bool {
        let runtimePath = URL(fileURLWithPath: dataDir).appendingPathComponent("runtime.json")
        guard let data = try? Data(contentsOf: runtimePath),
              let runtime = try? DaemonClient.decodeRuntime(from: data) else {
            return false
        }
        do {
            let health = try await client.checkHealth(ipcAddr: runtime.ipcAddr)
            guard health.ok else { return false }
            client.configure(ipcAddr: runtime.ipcAddr, token: runtime.ipcToken)
            connected = true
            return true
        } catch {
            return false
        }
    }

    private func bundledDaemonBinary() -> URL? {
        let fm = FileManager.default
        var candidates: [URL] = []

        if let exeURL = Bundle.main.executableURL {
            candidates.append(exeURL.deletingLastPathComponent().appendingPathComponent("egresscoped"))
        }
        if let bundleParent = Bundle.main.bundleURL.deletingLastPathComponent() as URL? {
            candidates.append(bundleParent.appendingPathComponent("egresscoped"))
        }
        candidates.append(URL(fileURLWithPath: FileManager.default.currentDirectoryPath).appendingPathComponent("build/egresscoped"))

        for url in candidates where fm.isExecutableFile(atPath: url.path) {
            return url
        }
        return nil
    }

    private var userCoreOverrideDir: URL {
        URL(fileURLWithPath: dataDir)
            .resolvingSymlinksInPath()
            .appendingPathComponent("core-override", isDirectory: true)
    }

    private func verifiedUserCoreOverrideBinary() -> (binaryURL: URL, sigURL: URL, buildNumber: Int)? {
        let fm = FileManager.default
        let binURL = userCoreOverrideDir.appendingPathComponent("egresscoped")
        let sigURL = userCoreOverrideDir.appendingPathComponent("egresscoped.sig")
        guard fm.isExecutableFile(atPath: binURL.path),
              fm.isReadableFile(atPath: sigURL.path),
              let sigText = try? String(contentsOf: sigURL, encoding: .utf8),
              let trustedKeys = CoreUpdater.loadBundledTrustedKeysText(),
              let verifiedBuild = try? CoreUpdater.verifyEd25519Signature(
                binaryURL: binURL,
                sigText: sigText,
                trustedKeysText: trustedKeys
              ) else {
            return nil
        }
        return (binURL, sigURL, verifiedBuild)
    }

    private func resolvedDaemonBinary() -> URL? {
        let bundledBuild = bundledCoreBaseline.buildNumber
        if let override = verifiedUserCoreOverrideBinary() {
            if bundledBuild <= 0 || override.buildNumber >= bundledBuild {
                return override.binaryURL
            }
            // A newer full App bundle was installed; clean up stale user-mode override.
            try? FileManager.default.removeItem(at: userCoreOverrideDir)
        }
        return bundledDaemonBinary()
    }

    private func resolvedCoreDirectory() -> URL? {
        let fm = FileManager.default
        var candidates: [URL] = []

        if let resURL = Bundle.main.resourceURL {
            candidates.append(resURL.appendingPathComponent("core"))
        }
        if let exeURL = Bundle.main.executableURL {
            candidates.append(exeURL.deletingLastPathComponent().appendingPathComponent("core"))
        }
        candidates.append(URL(fileURLWithPath: FileManager.default.currentDirectoryPath).appendingPathComponent("build/core"))

        for url in candidates where fm.fileExists(atPath: url.appendingPathComponent("geoip.metadb").path)
            || fm.isExecutableFile(atPath: url.appendingPathComponent("mihomo").path) {
            return url
        }
        return nil
    }

    private func spawnUserDaemon() throws {
        guard let daemonURL = resolvedDaemonBinary() else {
            throw NSError(
                domain: "Egresscope",
                code: 1,
                userInfo: [NSLocalizedDescriptionKey: "未找到 egresscoped 守护进程二进制文件（请使用 make bundle 打包运行）"]
            )
        }

        let proc = Process()
        proc.executableURL = daemonURL
        var args = ["-mode", "user", "-data-dir", dataDir, "-ipc-port", "\(ipcPort)"]
        if let coreDir = resolvedCoreDirectory() {
            args.append(contentsOf: ["-core-dir", coreDir.path])
        }
        proc.arguments = args
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        try proc.run()
        spawnedDaemon = proc
    }

    private var isForegroundOrVisible: Bool {
        if isMenuBarVisible || NSApp.isActive {
            return true
        }
        return NSApp.windows.contains { win in
            win.isVisible && !win.isMiniaturized && !win.className.contains("StatusBar")
        }
    }

    private var menuBarShowsLiveSpeed: Bool {
        let raw = UserDefaults.standard.string(forKey: MenuBarDisplayStyle.defaultsKey) ?? MenuBarDisplayStyle.iconAndSpeed.rawValue
        return MenuBarDisplayStyle.resolve(raw).showsLiveSpeed
    }

    private func startPollingLoop() {
        pollingTask = Task { [weak self] in
            var tick = 0
            while !Task.isCancelled {
                guard let self else { return }
                await self.pollTick(tick: tick)
                tick += 1
                let delayMs: Int = (self.isForegroundOrVisible || (self.menuBarShowsLiveSpeed && self.status.running)) ? 1000 : 5000
                try? await Task.sleep(for: .milliseconds(delayMs))
            }
        }
    }

    private func pollTick(tick: Int) async {
        if !connected {
            if await tryAttachRunningDaemon() {
                await refreshAll()
            } else if spawnedDaemon == nil || spawnedDaemon?.isRunning == false {
                await connectOrStartDaemon()
            }
            return
        }

        let visible = isForegroundOrVisible
        do {
            let nextStatus = try await client.getStatus()
            applyStatus(nextStatus)
            if visible || tick % 15 == 0 {
                let rss = Self.currentAppResidentMemory()
                if abs(rss - appMemoryBytes) > 512 * 1024 || appMemoryBytes == 0 {
                    appMemoryBytes = rss
                }
            }
            if !nextStatus.lastError.isEmpty && errorBanner != nextStatus.lastError {
                self.errorBanner = nextStatus.lastError
            }
            if (visible && tick % 4 == 0) || (!visible && tick % 15 == 0) {
                await refreshProfiles()
            }
            if nextStatus.proxyRunning {
                if (visible && (selectedTab == .proxies || selectedTab == .overview || isMenuBarVisible || tick % 4 == 0)) || (!visible && tick % 15 == 0) {
                    await refreshProxies()
                }
                if visible && selectedTab == .proxies && tick % 2 == 0 {
                    await refreshSmartStatus()
                }
            } else if !proxies.isEmpty {
                self.proxies = [:]
                rebuildSortedProxyGroups()
            }
            if nextStatus.running {
                if visible && (selectedTab == .connections || (selectedTab == .overview && tick % 2 == 0)) {
                    await refreshConnections()
                }
            } else {
                if !connections.connections.isEmpty || connections.downloadTotal != 0 || connections.uploadTotal != 0 || connections.memory != 0 {
                    self.connections = ConnectionsSnapshot(downloadTotal: 0, uploadTotal: 0, memory: 0, connections: [])
                }
                clearConnectionRateHistory()
            }
            if visible && selectedTab == .logs {
                await refreshLogs()
            }
            if visible && selectedTab == .rules && tick % 4 == 0 {
                await refreshRules()
            }
            if visible && selectedTab == .gateway && tick % 2 == 0 {
                await refreshGatewayDevices()
            } else if nextStatus.gatewayActive && ((visible && tick % 6 == 0) || (!visible && tick % 15 == 0)) {
                await refreshGatewayDevices()
            }
        } catch {
            connected = false
            client.reset()
        }
    }

    func refreshAll() async {
        do {
            let nextStatus = try await client.getStatus()
            applyStatus(nextStatus)
            let rss = Self.currentAppResidentMemory()
            if abs(rss - appMemoryBytes) > 512 * 1024 || appMemoryBytes == 0 {
                appMemoryBytes = rss
            }
            await refreshProfiles()
            await refreshRules()
            await refreshGatewayDevices()
            if nextStatus.proxyRunning {
                await refreshProxies()
                await refreshSmartStatus()
            }
            if nextStatus.running {
                await refreshConnections()
            }
            await refreshLogs()
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func refreshProfiles() async {
        do {
            let resp = try await client.getProfiles()
            if self.profiles != resp.profiles {
                self.profiles = resp.profiles
            }
            if self.activeProfileId != resp.activeProfileId {
                self.activeProfileId = resp.activeProfileId
            }
            if self.activeProfileIds != resp.activeProfileIds {
                self.activeProfileIds = resp.activeProfileIds
            }
        } catch {
            // Keep existing list on transient poll failure.
        }
    }

    func refreshProxies() async {
        do {
            let next = try await client.getProxies()
            if self.proxies != next {
                self.proxies = next
                rebuildSortedProxyGroups()
            }
        } catch {
            // Core may be restarting.
        }
    }

    func refreshSmartStatus(userInitiated: Bool = false) async {
        do {
            let next = try await client.getSmartStatus()
            if self.smartStatus != next {
                self.smartStatus = next
            }
            if userInitiated {
                errorBanner = nil
                showToast("智能选路评分已刷新")
            }
        } catch {
            if userInitiated {
                errorBanner = "刷新智能选路状态失败：\(error.localizedDescription)"
            }
        }
    }

    func resetSmartRouting(group: String? = nil) async {
        guard connected else { return }
        do {
            let next = try await client.resetSmart(group: group)
            self.smartStatus = next
            await refreshProxies()
            showToast(group == nil ? "已重置全部智能选路学习数据" : "已重置 \(group!) 学习数据")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func clearConnectionRateHistory() {
        prevConnectionTotals = [:]
        prevConnectionsSampleAt = nil
        if !connectionRates.isEmpty {
            connectionRates = [:]
        }
    }

    func refreshConnections(userInitiated: Bool = false) async {
        do {
            let next = try await client.getConnections()
            let now = Date()
            let computed = ConnectionRateTracker.computeRates(
                previousTotals: prevConnectionTotals,
                previousAt: prevConnectionsSampleAt,
                snapshot: next,
                now: now
            )
            prevConnectionTotals = computed.nextTotals
            prevConnectionsSampleAt = now
            if self.connections != next {
                self.connections = next
            }
            if self.connectionRates != computed.rates {
                self.connectionRates = computed.rates
            }
            if userInitiated {
                errorBanner = nil
                showToast("连接列表已刷新（\(next.connections.count) 条活跃连接）")
            }
        } catch {
            if userInitiated {
                errorBanner = "刷新连接列表失败：\(error.localizedDescription)"
            }
        }
    }

    func refreshLogs(userInitiated: Bool = false) async {
        do {
            let next = try await client.getLogs()
            if self.logs != next {
                self.logs = next
            }
            if userInitiated {
                errorBanner = nil
                showToast("已刷新日志（共 \(next.count) 条）")
            }
        } catch {
            if userInitiated {
                errorBanner = "刷新日志失败：\(error.localizedDescription)"
            }
        }
    }

    func refreshGatewayDevices(userInitiated: Bool = false) async {
        guard connected else { return }
        do {
            let next = try await client.getGatewayDevices(forceRefresh: userInitiated)
            if self.gatewayDevices != next {
                self.gatewayDevices = next
            }
            if userInitiated {
                errorBanner = nil
                showToast("局域网设备已刷新（\(next.onlineCount) 台在线）")
            }
        } catch {
            if userInitiated {
                errorBanner = "刷新局域网设备失败：\(error.localizedDescription)"
            }
        }
    }

    func saveGatewayDevice(
        existingId: String? = nil,
        ip: String,
        mac: String = "",
        name: String,
        icon: String,
        policy: String,
        note: String
    ) async throws {
        let payload = GatewayDeviceUpsertRequest(
            id: existingId,
            mac: mac.isEmpty ? nil : mac,
            ip: ip,
            name: name,
            icon: icon,
            policy: policy,
            note: note,
            closeConnections: true
        )
        let next: GatewayDevicesSnapshot
        if let existingId, !existingId.isEmpty {
            next = try await client.updateGatewayDevice(id: existingId, payload: payload)
        } else {
            next = try await client.upsertGatewayDevice(payload)
        }
        self.gatewayDevices = next
        errorBanner = nil
        showToast("已保存设备配置：\(name.isEmpty ? ip : name)")
    }

    func setGatewayDevicePolicy(device: GatewayDevice, policy: String) async {
        guard connected else { return }
        do {
            let payload = GatewayDeviceUpsertRequest(
                id: device.id,
                mac: device.mac.isEmpty ? nil : device.mac,
                ip: device.ip,
                name: device.alias,
                icon: device.icon,
                policy: policy,
                note: device.note,
                closeConnections: true
            )
            let next = try await client.updateGatewayDevice(id: device.id, payload: payload)
            self.gatewayDevices = next
            errorBanner = nil
            let label = policy.isEmpty ? "跟随规则" : policy
            showToast("已将「\(device.name)」切换为 \(label)")
        } catch {
            errorBanner = "更新设备策略失败：\(error.localizedDescription)"
        }
    }

    func deleteGatewayDevice(_ device: GatewayDevice) async {
        guard connected else { return }
        do {
            let next = try await client.deleteGatewayDevice(id: device.id)
            self.gatewayDevices = next
            errorBanner = nil
            showToast("已移除设备记录：\(device.name)")
        } catch {
            errorBanner = "移除设备失败：\(error.localizedDescription)"
        }
    }

    func disconnectGatewayDevice(_ device: GatewayDevice) async {
        guard connected else { return }
        do {
            let closed = try await client.disconnectGatewayDevice(id: device.id)
            await refreshGatewayDevices()
            await refreshConnections()
            errorBanner = nil
            showToast("已断开「\(device.name)」的 \(closed) 条活跃连接")
        } catch {
            errorBanner = "断开设备连接失败：\(error.localizedDescription)"
        }
    }

    func inspectConnectionsForDevice(_ device: GatewayDevice) {
        connectionFilterSeed = device.ip
        selectedTab = .connections
        if connected {
            Task { await refreshConnections() }
        }
    }

    func toggleCoreRunning() async {
        busyMessage = status.proxyRunning ? "正在关闭网络代理..." : "正在开启网络代理..."
        defer { busyMessage = nil }
        do {
            let next = status.proxyRunning ? try await client.stopCore() : try await client.startCore()
            applyStatus(next)
            errorBanner = nil
            if next.proxyRunning {
                await refreshProxies()
            } else if !proxies.isEmpty {
                proxies = [:]
                rebuildSortedProxyGroups()
            }
        } catch let err as DaemonClientError where err.apiCode == "service_required" {
            showServiceInstallPrompt = true
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func setTailscaleEnabled(_ enabled: Bool) async {
        let cur = status.settings.tailscale
        let req = TailscaleUpdateRequest(
            enabled: enabled,
            hostname: cur.hostname,
            authKey: nil,
            clearAuthKey: false,
            controlUrl: cur.controlUrl,
            exitNode: cur.exitNode,
            exitNodeAllowLan: cur.exitNodeAllowLan,
            acceptRoutes: cur.acceptRoutes,
            acceptDns: cur.acceptDns,
            ephemeral: cur.ephemeral,
            defaultUpstream: cur.defaultUpstream,
            extraRoutes: cur.extraRoutes
        )
        await saveTailscale(req)
    }

    var bundledCoreBaseline: CoreBundledBaseline {
        if let previewBundledBaseline {
            return previewBundledBaseline
        }
        return CoreBundledBaseline.loadFromBundle()
    }

    var liveDaemonBuild: Int {
        CoreUpdater.parseDaemonBuildNumber(status.daemonVersion)
    }

    var isRunningHotUpgradedCore: Bool {
        guard connected else { return false }
        let liveBuild = liveDaemonBuild
        let bundledBuild = bundledCoreBaseline.buildNumber
        let liveCore = status.coreVersion.trimmingCharacters(in: .whitespacesAndNewlines)
        let bundledCore = bundledCoreBaseline.mihomoVersion.trimmingCharacters(in: .whitespacesAndNewlines)

        if status.mode == "service" {
            if liveBuild > 0 && bundledBuild > 0 {
                if liveBuild < bundledBuild {
                    return false
                }
                if liveBuild > bundledBuild {
                    return true
                }
            }
            if serviceBinaryMismatch && !liveCore.isEmpty && !bundledCore.isEmpty && liveCore != bundledCore {
                return true
            }
            return false
        }

        if liveBuild > 0 && bundledBuild > 0 && liveBuild > bundledBuild {
            return true
        }
        if !previewMode, verifiedUserCoreOverrideBinary() != nil {
            return true
        }
        return false
    }

    var expectedDaemonVersion: String {
        let info = Bundle.main.infoDictionary
        let shortVer = (info?["CFBundleShortVersionString"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let build = (info?["CFBundleVersion"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        guard !shortVer.isEmpty, !build.isEmpty else { return "" }
        return "\(shortVer)-\(build)"
    }

    var serviceNeedsUpgrade: Bool {
        guard connected, status.mode == "service" else { return false }
        let live = status.daemonVersion.trimmingCharacters(in: .whitespacesAndNewlines)
        if live == "dev" { return false }

        let liveBuild = liveDaemonBuild
        let bundledBuild = bundledCoreBaseline.buildNumber
        if liveBuild > 0 && bundledBuild > 0 {
            if liveBuild > bundledBuild {
                // Service Mode is running an independently hot-upgraded newer core package.
                return false
            }
            if liveBuild < bundledBuild {
                return true
            }
            return serviceBinaryMismatch
        }

        if serviceBinaryMismatch { return true }
        let expected = expectedDaemonVersion
        guard !expected.isEmpty else { return false }
        return live.isEmpty || live != expected
    }

    var serviceUpgradeReasonIsBinaryHash: Bool {
        guard serviceBinaryMismatch, serviceNeedsUpgrade else { return false }
        let expected = expectedDaemonVersion
        let live = status.daemonVersion.trimmingCharacters(in: .whitespacesAndNewlines)
        return !expected.isEmpty && live == expected
    }

    private func scheduleServiceBinaryCheck(force: Bool) {
        guard !previewMode else { return }
        guard connected, status.mode == "service" else {
            serviceBinaryCheckTask?.cancel()
            serviceBinaryCheckTask = nil
            lastVerifiedServiceKey = nil
            if serviceBinaryMismatch {
                serviceBinaryMismatch = false
            }
            return
        }
        let checkKey = "\(status.mode):\(status.daemonPid):\(status.daemonVersion):\(status.serviceInstalled)"
        if !force && lastVerifiedServiceKey == checkKey {
            return
        }
        lastVerifiedServiceKey = checkKey
        guard let bundledURL = bundledDaemonBinary() else {
            if serviceBinaryMismatch {
                serviceBinaryMismatch = false
            }
            return
        }
        serviceBinaryCheckTask?.cancel()
        serviceBinaryCheckTask = Task { [weak self] in
            let differs = await Task.detached(priority: .utility) {
                ServiceBinaryVerifier.binaryDiffers(bundledURL: bundledURL)
            }.value
            guard !Task.isCancelled, let self else { return }
            if self.serviceBinaryMismatch != differs {
                self.serviceBinaryMismatch = differs
            }
        }
    }

    private func refreshServiceBinaryMismatchNow() async {
        guard !previewMode, connected, status.mode == "service", let bundledURL = bundledDaemonBinary() else {
            serviceBinaryMismatch = false
            lastVerifiedServiceKey = nil
            return
        }
        serviceBinaryCheckTask?.cancel()
        serviceBinaryCheckTask = nil
        let differs = await Task.detached(priority: .utility) {
            ServiceBinaryVerifier.binaryDiffers(bundledURL: bundledURL)
        }.value
        serviceBinaryMismatch = differs
        lastVerifiedServiceKey = "\(status.mode):\(status.daemonPid):\(status.daemonVersion):\(status.serviceInstalled)"
    }

    func setSystemProxy(_ enabled: Bool) async {
        var next = status.settings
        next.systemProxy = enabled
        if enabled {
            next.proxyEnabled = true
        }
        await applySettings(next)
    }

    func setTUNEnabled(_ enabled: Bool) async {
        if enabled && !status.privileged {
            showServiceInstallPrompt = true
            return
        }
        var next = status.settings
        next.tunEnabled = enabled
        if enabled {
            next.proxyEnabled = true
        } else {
            next.gatewayMode = false
        }
        await applySettings(next)
    }

    func setGatewayMode(_ enabled: Bool) async {
        if enabled && !status.privileged {
            showServiceInstallPrompt = true
            return
        }
        var next = status.settings
        next.gatewayMode = enabled
        if enabled {
            next.tunEnabled = true
            next.proxyEnabled = true
        }
        await applySettings(
            next,
            toastMessage: enabled ? "已开启局域网网关模式（端口 53 DNS 与 L3 路由转发就绪）" : "已关闭局域网网关模式"
        )
        await refreshGatewayDevices()
    }

    func setMode(_ mode: String) async {
        var next = status.settings
        next.mode = mode
        await applySettings(next)
        if selectedTab == .gateway || status.gatewayActive {
            await refreshGatewayDevices()
        }
    }

    func setAllowLan(_ enabled: Bool) async {
        var next = status.settings
        next.allowLan = enabled
        await applySettings(next)
        if selectedTab == .gateway {
            await refreshGatewayDevices()
        }
    }

    func setAgentEnabled(_ enabled: Bool) async {
        var next = status.settings
        next.agent.enabled = enabled
        await applySettings(next, toastMessage: enabled ? "已开启 AI Agent 接入" : "已关闭 AI Agent 接入")
    }

    func setAgentAutoRollback(_ enabled: Bool) async {
        var next = status.settings
        next.agent.autoRollback = enabled
        await applySettings(next, toastMessage: enabled ? "已开启防断网自动回滚" : "已关闭防断网自动回滚")
    }

    func setAgentAllowHighRisk(_ enabled: Bool) async {
        var next = status.settings
        next.agent.allowHighRisk = enabled
        await applySettings(next, toastMessage: enabled ? "已允许 AI Agent 执行高危操作" : "已锁定高危操作保护")
    }

    nonisolated static func buildLocalMCPConfigJSON(daemonPath: String) -> String {
        let payload: [String: Any] = [
            "mcpServers": [
                "egresscope": [
                    "command": daemonPath,
                    "args": ["mcp"]
                ]
            ]
        ]
        if let data = try? JSONSerialization.data(withJSONObject: payload, options: [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes]),
           let text = String(data: data, encoding: .utf8) {
            return text
        }
        return #"{"mcpServers":{"egresscope":{"command":"\#(daemonPath)","args":["mcp"]}}}"#
    }

    func preferredAgentDaemonPath() -> String {
        let standardAppBin = "/Applications/Egresscope.app/Contents/MacOS/egresscoped"
        if FileManager.default.isExecutableFile(atPath: standardAppBin) {
            return standardAppBin
        }
        return resolvedDaemonBinary()?.path ?? standardAppBin
    }

    func refreshAgentIntegrationStatus() {
        let home = FileManager.default.homeDirectoryForCurrentUser
        let cliURL = home.appendingPathComponent(".local/bin/egressctl")
        let agySkillURL = home.appendingPathComponent(".agents/skills/egresscope/SKILL.md")
        let claudeSkillURL = home.appendingPathComponent(".claude/skills/egresscope/SKILL.md")
        Task.detached(priority: .utility) { [weak self] in
            let fm = FileManager.default
            let ok = fm.isExecutableFile(atPath: cliURL.path)
                && fm.fileExists(atPath: agySkillURL.path)
                && fm.fileExists(atPath: claudeSkillURL.path)
            await MainActor.run { [weak self] in
                if self?.agentIntegrationInstalled != ok {
                    self?.agentIntegrationInstalled = ok
                }
            }
        }
    }

    func installAgentIntegration() async {
        guard !installingAgentIntegration else { return }
        guard let daemonURL = resolvedDaemonBinary() else {
            errorBanner = "未找到内置 egresscoped 组件，请重新安装 Egresscope.app"
            return
        }
        let targetBinPath = preferredAgentDaemonPath()
        installingAgentIntegration = true
        defer { installingAgentIntegration = false }

        let result: Result<Void, Error> = await Task.detached(priority: .userInitiated) {
            let proc = Process()
            proc.executableURL = daemonURL
            proc.arguments = ["skill", "install", "--binary", targetBinPath]
            let errPipe = Pipe()
            proc.standardOutput = Pipe()
            proc.standardError = errPipe
            do {
                try proc.run()
                proc.waitUntilExit()
                if proc.terminationStatus != 0 {
                    let errData = errPipe.fileHandleForReading.readDataToEndOfFile()
                    let msg = String(data: errData, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "exit \(proc.terminationStatus)"
                    throw NSError(domain: "EgresscopeAgent", code: Int(proc.terminationStatus), userInfo: [NSLocalizedDescriptionKey: msg])
                }
                return .success(())
            } catch {
                return .failure(error)
            }
        }.value

        switch result {
        case .success:
            agentIntegrationInstalled = true
            errorBanner = nil
            showToast("已安装 ~/.local/bin/egressctl 与全局 Agent Skill")
        case .failure(let err):
            errorBanner = "安装 AI Agent 工具链失败：\(err.localizedDescription)"
        }
    }

    func copyLocalMCPConfig() {
        let json = Self.buildLocalMCPConfigJSON(daemonPath: preferredAgentDaemonPath())
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(json, forType: .string)
        showToast("MCP Server 配置已复制到剪贴板")
    }

    func refreshEgress() async {
        guard !refreshingEgress, connected else { return }
        refreshingEgress = true
        defer { refreshingEgress = false }
        do {
            let info = try await client.refreshEgress()
            var next = status
            next.egress = info
            status = next
        } catch {
            // Keep cached egress info on transient failure.
        }
    }

    func checkServices() async {
        guard !probingServices, connected else { return }
        probingServices = true
        defer { probingServices = false }
        do {
            let snap = try await client.checkServices()
            var next = status
            next.services = snap
            status = next
        } catch {
            // Keep cached service status on transient failure.
        }
    }

    func saveTailscale(_ payload: TailscaleUpdateRequest) async {
        busyMessage = "正在应用 Tailscale 配置..."
        defer { busyMessage = nil }
        do {
            let next = try await client.updateTailscale(payload)
            applyStatus(next)
            await refreshProxies()
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func logoutTailscale() async {
        busyMessage = "正在重置 Tailscale 登录状态..."
        defer { busyMessage = nil }
        do {
            let next = try await client.logoutTailscale()
            applyStatus(next)
            await refreshProxies()
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func retryTailscaleConnect() async {
        guard connected else { return }
        do {
            let next = try await client.connectTailscale()
            applyStatus(next)
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func requestTailscaleLogin() async {
        guard connected else { return }
        do {
            let next = try await client.requestTailscaleLogin()
            applyStatus(next)
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func setTailscaleExitNode(_ exitNode: String) async {
        guard connected, !switchingExitNode else { return }
        switchingExitNode = true
        defer { switchingExitNode = false }
        do {
            let next = try await client.setTailscaleExitNode(exitNode)
            applyStatus(next)
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func pingTailscalePeer(_ addr: String) async -> TailscalePingResult {
        guard connected else {
            return TailscalePingResult(target: addr, error: "后台未连接")
        }
        do {
            return try await client.pingTailscalePeer(addr)
        } catch {
            return TailscalePingResult(target: addr, error: error.localizedDescription)
        }
    }

    func setGeoAutoUpdate(_ enabled: Bool) async {
        var next = status.settings
        next.geoAutoUpdate = enabled
        await applySettings(next)
    }

    func setGeoUpdateInterval(_ hours: Int) async {
        var next = status.settings
        next.geoUpdateInterval = hours
        await applySettings(next)
    }

    func updateGeoIP() async {
        updatingGeoIP = true
        defer { updatingGeoIP = false }
        do {
            _ = try await client.updateGeoIP()
            await refreshAll()
            errorBanner = nil
            showToast("GeoIP 数据库已更新")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func importGeoIP(fileURL: URL) async {
        updatingGeoIP = true
        defer { updatingGeoIP = false }
        do {
            let scoped = fileURL.startAccessingSecurityScopedResource()
            defer {
                if scoped {
                    fileURL.stopAccessingSecurityScopedResource()
                }
            }
            let data = try Data(contentsOf: fileURL)
            _ = try await client.importGeoIP(data: data)
            await refreshAll()
            errorBanner = nil
            showToast("GeoIP 数据库已导入：\(fileURL.lastPathComponent)")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func applySettings(_ settings: Settings, toastMessage: String? = nil) async {
        busyMessage = "正在应用配置..."
        defer { busyMessage = nil }
        do {
            let next = try await client.updateSettings(settings)
            applyStatus(next)
            errorBanner = nil
            if next.running {
                await refreshProxies()
            }
            if let toastMessage {
                showToast(toastMessage)
            }
        } catch let err as DaemonClientError where err.apiCode == "service_required" {
            showServiceInstallPrompt = true
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func importProfile(name: String, url: String, kind: String = "subscription") async throws {
        busyMessage = "正在拉取订阅并校验节点…"
        defer { busyMessage = nil }
        _ = try await client.addProfile(name: name, url: url, kind: kind, activate: true)
        await refreshAll()
        errorBanner = nil
    }

    func importLocalYAML(name: String, yaml: String, kind: String = "local_yaml") async throws {
        busyMessage = "正在校验并加载本地 YAML…"
        defer { busyMessage = nil }
        _ = try await client.addLocalYAMLProfile(name: name, yaml: yaml, kind: kind, activate: true)
        await refreshAll()
        errorBanner = nil
    }

    func editProfile(
        _ profile: Profile,
        name: String,
        url: String? = nil,
        yaml: String? = nil
    ) async throws {
        let hasURL = !(url?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
        let hasYAML = !(yaml?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
        if hasURL {
            busyMessage = "正在更新订阅链接并校验节点…"
        } else if hasYAML {
            busyMessage = "正在校验并更新本地 YAML…"
        } else {
            busyMessage = "正在保存配置…"
        }
        defer { busyMessage = nil }
        _ = try await client.editProfile(
            id: profile.id,
            name: name,
            url: url,
            yaml: yaml
        )
        await refreshAll()
        errorBanner = nil
    }

    func reconnectDaemon() async {
        busyMessage = "正在重连后台守护进程…"
        defer { busyMessage = nil }
        await connectOrStartDaemon()
    }

    func updateProfile(_ profile: Profile) async {
        busyMessage = "正在更新订阅 \(profile.name)..."
        defer { busyMessage = nil }
        do {
            _ = try await client.updateProfile(id: profile.id)
            await refreshAll()
            errorBanner = nil
            showToast("订阅「\(profile.name)」已刷新")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func activateProfile(_ profile: Profile) async {
        busyMessage = "正在切换订阅 \(profile.name)..."
        defer { busyMessage = nil }
        do {
            let next = try await client.activateProfile(id: profile.id)
            applyStatus(next)
            await refreshAll()
            errorBanner = nil
            showToast("已切换至「\(profile.name)」")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func setProfileEnabled(_ profile: Profile, enabled: Bool) async {
        busyMessage = enabled ? "正在加入节点池：\(profile.name)..." : "正在移出节点池：\(profile.name)..."
        defer { busyMessage = nil }
        do {
            let next = try await client.toggleProfile(id: profile.id, enabled: enabled)
            applyStatus(next)
            await refreshAll()
            errorBanner = nil
            if enabled {
                if next.activeProfileIds.count >= 2 {
                    showToast("已将「\(profile.name)」加入混合节点池（共 \(next.activeProfileIds.count) 个订阅）")
                } else {
                    showToast("已启用「\(profile.name)」")
                }
            } else {
                showToast("已停用「\(profile.name)」")
            }
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func deleteProfile(_ profile: Profile) async {
        busyMessage = "正在删除订阅..."
        defer { busyMessage = nil }
        do {
            let resp = try await client.deleteProfile(id: profile.id)
            self.profiles = resp.profiles
            self.activeProfileId = resp.activeProfileId
            self.activeProfileIds = resp.activeProfileIds
            await refreshAll()
            errorBanner = nil
            showToast("已删除配置「\(profile.name)」")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func selectProxy(group: String, node: String) async {
        do {
            try await client.selectProxy(group: group, target: node)
            await refreshProxies()
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func testGroupLatency(group: String) async {
        testingLatencyGroup = group
        defer { testingLatencyGroup = nil }
        do {
            let delays = try await client.testGroupDelay(group: group)
            for (k, v) in delays {
                groupDelays[k] = v
            }
            await refreshProxies()
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func testSingleLatency(node: String) async {
        do {
            let delay = try await client.testProxyDelay(name: node)
            groupDelays[node] = delay
            await refreshProxies()
        } catch {
            groupDelays[node] = -1
        }
    }

    func closeAllConnections() async {
        do {
            try await client.closeAllConnections()
            clearConnectionRateHistory()
            await refreshConnections()
            showToast("已断开全部活跃连接")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func closeConnection(id: String) async {
        do {
            try await client.closeConnection(id: id)
            await refreshConnections()
            showToast("已断开该连接")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    // MARK: - Rules

    func showToast(_ message: String, actionLabel: String? = nil, action: (() -> Void)? = nil) {
        toastDismissTask?.cancel()
        toastMessage = message
        let payload = ToastPayload(message: message, actionLabel: actionLabel, action: action)
        activeToast = payload
        let duration: Duration = actionLabel == nil ? .seconds(2.8) : .seconds(6.0)
        toastDismissTask = Task { [weak self] in
            try? await Task.sleep(for: duration)
            guard !Task.isCancelled else { return }
            if self?.activeToast?.id == payload.id {
                self?.activeToast = nil
                self?.toastMessage = nil
            }
        }
    }

    func dismissToast() {
        toastDismissTask?.cancel()
        activeToast = nil
        toastMessage = nil
    }

    private func applyRulesWorkspace(_ ws: RulesWorkspace) {
        if rulesWorkspace != ws {
            rulesWorkspace = ws
        }
        if status.rulesSummary != ws.summary {
            status.rulesSummary = ws.summary
        }
    }

    func refreshRules() async {
        guard connected, !previewMode else { return }
        do {
            let ws = try await client.getRules()
            applyRulesWorkspace(ws)
        } catch {
            // Preserve existing workspace on transient failure.
        }
    }

    func addCustomRule(content: String, placement: String = "before", note: String = "", enabled: Bool = true) async throws {
        let ws = try await client.addCustomRule(content: content, placement: placement, note: note, enabled: enabled)
        applyRulesWorkspace(ws)
        errorBanner = nil
        showToast("已添加规则并热重载")
    }

    func addQuickCustomRule(content: String, note: String = "") async {
        guard connected else { return }
        do {
            try await addCustomRule(content: content, placement: "before", note: note, enabled: true)
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func updateCustomRule(id: String, content: String? = nil, placement: String? = nil, note: String? = nil, enabled: Bool? = nil) async throws {
        let ws = try await client.updateCustomRule(id: id, content: content, placement: placement, note: note, enabled: enabled)
        applyRulesWorkspace(ws)
        errorBanner = nil
        showToast("规则已更新并生效")
    }

    func toggleCustomRule(id: String, enabled: Bool) async {
        guard connected else { return }
        do {
            let ws = try await client.updateCustomRule(id: id, enabled: enabled)
            applyRulesWorkspace(ws)
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func deleteCustomRule(id: String) async {
        guard connected else { return }
        do {
            let ws = try await client.deleteCustomRule(id: id)
            applyRulesWorkspace(ws)
            errorBanner = nil
            showToast("自定义规则已删除")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func moveCustomRule(id: String, direction: String) async {
        guard connected else { return }
        do {
            let ws = try await client.moveCustomRule(id: id, direction: direction)
            applyRulesWorkspace(ws)
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func addRuleSet(name: String, url: String, policy: String, interval: Int, behavior: String, format: String) async throws {
        let ws = try await client.addRuleSet(name: name, url: url, policy: policy, interval: interval, behavior: behavior, format: format)
        applyRulesWorkspace(ws)
        errorBanner = nil
        showToast("规则集已添加并热重载")
    }

    func updateRuleSet(
        id: String,
        name: String? = nil,
        url: String? = nil,
        policy: String? = nil,
        interval: Int? = nil,
        behavior: String? = nil,
        format: String? = nil,
        enabled: Bool? = nil
    ) async throws {
        let ws = try await client.updateRuleSet(id: id, name: name, url: url, policy: policy, interval: interval, behavior: behavior, format: format, enabled: enabled)
        applyRulesWorkspace(ws)
        errorBanner = nil
        if enabled == nil {
            showToast("规则集已更新并生效")
        }
    }

    func toggleRuleSet(id: String, enabled: Bool) async {
        guard connected else { return }
        do {
            let ws = try await client.updateRuleSet(id: id, enabled: enabled)
            applyRulesWorkspace(ws)
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func deleteRuleSet(id: String) async {
        guard connected else { return }
        do {
            let ws = try await client.deleteRuleSet(id: id)
            applyRulesWorkspace(ws)
            errorBanner = nil
            showToast("规则集已删除")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func moveRuleSet(id: String, direction: String) async {
        guard connected else { return }
        do {
            let ws = try await client.moveRuleSet(id: id, direction: direction)
            applyRulesWorkspace(ws)
            errorBanner = nil
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func traceRoute(target: String, network: String = "tcp") async {
        let trimmed = target.trimmingCharacters(in: .whitespacesAndNewlines)
        guard connected, !trimmed.isEmpty, !tracingRoute else { return }
        tracingRoute = true
        defer { tracingRoute = false }
        do {
            routeTraceResult = try await client.traceRoute(target: trimmed, network: network)
            errorBanner = nil
        } catch {
            errorBanner = "分流诊断失败：\(error.localizedDescription)"
        }
    }

    func clearRouteTrace() {
        routeTraceResult = nil
    }

    func refreshRuleSets(id: String? = nil) async {
        guard connected, !refreshingRuleSets else { return }
        refreshingRuleSets = true
        defer { refreshingRuleSets = false }
        do {
            let count = try await client.refreshRuleSets(id: id)
            errorBanner = nil
            showToast(count > 0 ? "已刷新 \(count) 个规则源" : "没有已启用的规则集")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func resetRuleSets() async {
        guard connected else { return }
        busyMessage = "正在恢复默认规则集…"
        defer { busyMessage = nil }
        do {
            let ws = try await client.resetRuleSets()
            applyRulesWorkspace(ws)
            errorBanner = nil
            showToast("已恢复默认规则集（自定义规则已保留）")
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    func installServiceMode(enableTUNAfterward: Bool) async {
        let wasServiceMode = status.mode == "service"
        let chosenBin = wasServiceMode ? bundledDaemonBinary() : resolvedDaemonBinary()
        guard let daemonBin = chosenBin,
              let coreDir = resolvedCoreDirectory() else {
            errorBanner = "找不到 Egresscope 内置核心组件，无法安装 Service Mode"
            return
        }

        let previousDaemonPid = status.daemonPid
        let pubKeyPath = Bundle.main.resourceURL?.appendingPathComponent("egresscoped.pub").path
        let sigURL = Bundle.main.resourceURL?.appendingPathComponent("egresscoped.sig")

        busyMessage = wasServiceMode
            ? "正在升级 Service Mode..."
            : "正在等待管理员授权安装 Service Mode..."
        defer { busyMessage = nil }

        do {
            var didSelfUpgrade = false
            if wasServiceMode, let sigURL, FileManager.default.isReadableFile(atPath: sigURL.path) {
                busyMessage = "正在免密校验并升级后台服务..."
                do {
                    _ = try await client.selfUpgradeService(
                        appDaemonBin: daemonBin.path,
                        appSigPath: sigURL.path,
                        appCoreDir: coreDir.path
                    )
                    didSelfUpgrade = true
                } catch {
                    // Fall back to one-time admin authorization (e.g. first enrollment of trusted_keys.pub).
                    didSelfUpgrade = false
                }
            }

            if !didSelfUpgrade {
                let scripts = try await client.getServiceScripts(
                    appDaemonBin: daemonBin.path,
                    appCoreDir: coreDir.path,
                    appPubKeyPath: (pubKeyPath.map { FileManager.default.isReadableFile(atPath: $0) } == true) ? pubKeyPath : nil,
                    dataDir: dataDir,
                    ownerUID: Int(getuid()),
                    ownerGID: Int(getgid()),
                    ipcPort: ipcPort
                )

                if !wasServiceMode {
                    // Shut down user-mode daemon cleanly before LaunchDaemon binds the IPC port.
                    try? await client.shutdownDaemon()
                    spawnedDaemon?.terminate()
                    spawnedDaemon = nil
                    connected = false
                    client.reset()
                    try? await Task.sleep(for: .milliseconds(250))
                }

                busyMessage = wasServiceMode
                    ? "正在等待管理员授权升级 Service Mode..."
                    : "正在等待管理员授权安装 Service Mode..."
                try runAdminShellScript(scripts.installScript)
            }

            connected = false
            client.reset()
            lastVerifiedServiceKey = nil

            busyMessage = "正在等待 Service Mode 后台服务就绪..."
            for _ in 0..<50 {
                try? await Task.sleep(for: .milliseconds(150))
                if await tryAttachRunningDaemon() {
                    let st = try? await client.getStatus()
                    if let st, st.privileged,
                       (!wasServiceMode || previousDaemonPid <= 0 || st.daemonPid != previousDaemonPid) {
                        applyStatus(st)
                        if enableTUNAfterward {
                            var next = st.settings
                            next.tunEnabled = true
                            let updated = try await client.updateSettings(next)
                            applyStatus(updated)
                        }
                        await refreshAll()
                        await refreshServiceBinaryMismatchNow()
                        errorBanner = nil
                        showToast(wasServiceMode ? "Service Mode 已升级" : "Service Mode 已安装")
                        return
                    }
                }
            }
            errorBanner = "Service Mode 安装完成但等待服务连接超时，请检查 /Library/Logs/egresscope-daemon.err.log"
        } catch {
            errorBanner = error.localizedDescription
            if !connected {
                await connectOrStartDaemon()
            }
        }
    }

    func uninstallServiceMode() async {
        busyMessage = "正在卸载 Service Mode..."
        defer { busyMessage = nil }

        do {
            if status.settings.tunEnabled || status.settings.systemProxy {
                var next = status.settings
                next.tunEnabled = false
                next.systemProxy = false
                let updated = try await client.updateSettings(next)
                applyStatus(updated)
            }

            let uninstallScript: String
            if let daemonBin = resolvedDaemonBinary(), let coreDir = resolvedCoreDirectory(),
               let resp = try? await client.getServiceScripts(
                appDaemonBin: daemonBin.path,
                appCoreDir: coreDir.path,
                dataDir: dataDir,
                ownerUID: Int(getuid()),
                ownerGID: Int(getgid())
               ) {
                uninstallScript = resp.uninstallScript
            } else {
                uninstallScript = """
                set -e
                launchctl bootout system/com.egresscope.daemon >/dev/null 2>&1 || true
                rm -f '/Library/LaunchDaemons/com.egresscope.daemon.plist'
                rm -rf '/Library/Application Support/Egresscope'
                """
            }

            connected = false
            serviceBinaryMismatch = false
            lastVerifiedServiceKey = nil
            client.reset()
            try runAdminShellScript(uninstallScript)
            try? await Task.sleep(for: .milliseconds(300))
            await connectOrStartDaemon()
        } catch {
            errorBanner = error.localizedDescription
        }
    }

    private func runAdminShellScript(_ script: String) throws {
        let tmpFile = URL(fileURLWithPath: NSTemporaryDirectory())
            .appendingPathComponent("egresscope-admin-\(UUID().uuidString).sh")
        try script.write(to: tmpFile, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: tmpFile.path)
        defer { try? FileManager.default.removeItem(at: tmpFile) }

        let escapedPath = tmpFile.path
            .replacingOccurrences(of: "\\", with: "\\\\")
            .replacingOccurrences(of: "\"", with: "\\\"")
        let appleScriptSource = "do shell script \"/bin/bash '\" & \"\(escapedPath)\" & \"'\" with administrator privileges"

        guard let appleScript = NSAppleScript(source: appleScriptSource) else {
            throw NSError(domain: "Egresscope", code: 2, userInfo: [NSLocalizedDescriptionKey: "无法创建管理员授权脚本"])
        }
        var errDict: NSDictionary?
        appleScript.executeAndReturnError(&errDict)
        if let errDict {
            let num = errDict[NSAppleScript.errorNumber] as? Int ?? -1
            if num == -128 {
                throw NSError(domain: "Egresscope", code: -128, userInfo: [NSLocalizedDescriptionKey: "已取消管理员授权"])
            }
            let msg = (errDict[NSAppleScript.errorMessage] as? String) ?? "管理员授权命令执行失败"
            throw NSError(domain: "Egresscope", code: num, userInfo: [NSLocalizedDescriptionKey: msg])
        }
    }

    // MARK: - Software Updates

    var autoCheckUpdates: Bool {
        get { AppUpdater.autoCheckUpdatesDefault }
        set {
            UserDefaults.standard.set(newValue, forKey: AppUpdater.autoCheckDefaultsKey)
            objectWillChange.send()
        }
    }

    private var effectiveProxyPortForNetwork: Int? {
        guard status.proxyRunning, (1...65535).contains(status.settings.mixedPort) else {
            return nil
        }
        return status.settings.mixedPort
    }

    func checkForUpdates(silent: Bool = false) async {
        guard !previewMode, !updateState.checking else { return }
        updateState.checking = true
        updateState.error = nil
        if !silent {
            updateState.upToDate = false
        }

        do {
            let found = try await AppUpdater.checkForUpdate(proxyPort: effectiveProxyPortForNetwork)
            updateState.checking = false
            updateState.checkedOnce = true
            if let info = found {
                let isSameAsset = updateState.available?.tagName == info.tagName
                updateState.available = info
                updateState.upToDate = false
                if !isSameAsset {
                    updateState.downloadedDMGPath = nil
                    updateState.downloadProgress = nil
                }
                if !silent {
                    showToast("发现新版本 v\(info.versionName)")
                }
            } else {
                updateState.available = nil
                updateState.upToDate = true
                updateState.downloadedDMGPath = nil
                updateState.downloadProgress = nil
                if !silent {
                    showToast("当前已是最新版本 v\(AppUpdater.currentVersion)")
                }
            }
        } catch {
            updateState.checking = false
            updateState.checkedOnce = true
            if !silent {
                updateState.error = error.localizedDescription
                showToast("检查更新失败：\(error.localizedDescription)")
            }
        }
    }

    func downloadAvailableUpdate() {
        guard let info = updateState.available, !updateState.downloading else { return }
        activeDownloadHandle?.cancel()
        updateState.downloading = true
        updateState.downloadProgress = 0
        updateState.error = nil
        updateState.downloadedDMGPath = nil

        let proxyPort = effectiveProxyPortForNetwork
        activeDownloadHandle = AppUpdater.startDownload(
            info: info,
            proxyPort: proxyPort,
            onProgress: { [weak self] ratio in
                Task { @MainActor [weak self] in
                    guard let self, self.updateState.downloading else { return }
                    self.updateState.downloadProgress = ratio
                }
            },
            onFinish: { [weak self] result in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    self.activeDownloadHandle = nil
                    self.updateState.downloading = false
                    switch result {
                    case .success(let fileURL):
                        self.updateState.downloadProgress = 1.0
                        self.updateState.downloadedDMGPath = fileURL.path
                        self.showToast("已下载 \(fileURL.lastPathComponent)", actionLabel: "打开安装包") {
                            NSWorkspace.shared.open(fileURL)
                        }
                    case .failure(let error):
                        let nsError = error as NSError
                        self.updateState.downloadProgress = nil
                        if nsError.domain == NSURLErrorDomain && nsError.code == NSURLErrorCancelled {
                            return
                        }
                        self.updateState.error = "下载失败：\(error.localizedDescription)"
                    }
                }
            }
        )
    }

    func cancelUpdateDownload() {
        activeDownloadHandle?.cancel()
        activeDownloadHandle = nil
        updateState.downloading = false
        updateState.downloadProgress = nil
    }

    func openDownloadedUpdate() {
        guard let path = updateState.downloadedDMGPath, FileManager.default.fileExists(atPath: path) else {
            updateState.downloadedDMGPath = nil
            updateState.error = "安装包文件不存在，请重新下载"
            return
        }
        NSWorkspace.shared.open(URL(fileURLWithPath: path))
    }

    func revealDownloadedUpdate() {
        guard let path = updateState.downloadedDMGPath, FileManager.default.fileExists(atPath: path) else {
            updateState.downloadedDMGPath = nil
            updateState.error = "安装包文件不存在，请重新下载"
            return
        }
        NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
    }

    func dismissOverviewUpdateBanner() {
        updateState.dismissedBannerTag = updateState.available?.tagName
    }

    // MARK: - Independent Mihomo Core Hot-Upgrade

    var coreUpdateChannel: CoreUpdateChannel {
        get { CoreUpdateChannel.saved }
        set {
            let old = CoreUpdateChannel.saved
            guard old != newValue else { return }
            UserDefaults.standard.set(newValue.rawValue, forKey: CoreUpdateChannel.defaultsKey)
            coreUpdateState.available = nil
            coreUpdateState.upToDate = false
            coreUpdateState.error = nil
            objectWillChange.send()
        }
    }

    func checkForCoreUpdates(silent: Bool = false) async {
        guard !previewMode, !coreUpdateState.checking, !coreUpdateState.upgrading, !coreUpdateState.rollingBack else {
            return
        }
        coreUpdateState.checking = true
        coreUpdateState.error = nil
        if !silent {
            coreUpdateState.upToDate = false
        }

        let channel = coreUpdateChannel
        let liveCore = status.coreVersion
        let liveBuild = liveDaemonBuild

        do {
            let found = try await CoreUpdater.checkForCoreUpdate(
                channel: channel,
                liveCoreVersion: liveCore,
                liveDaemonBuild: liveBuild,
                proxyPort: effectiveProxyPortForNetwork
            )
            coreUpdateState.checking = false
            coreUpdateState.checkedOnce = true
            if let info = found {
                coreUpdateState.available = info
                coreUpdateState.upToDate = false
                if !silent {
                    showToast("发现可升级内核：Mihomo \(info.mihomoVersion)（\(channel.shortTitle)）")
                }
            } else {
                coreUpdateState.available = nil
                coreUpdateState.upToDate = true
                if !silent {
                    let currentLabel = liveCore.isEmpty ? bundledCoreBaseline.mihomoVersion : liveCore
                    showToast("当前内核已是 \(channel.shortTitle) 最新版本（\(currentLabel)）")
                }
            }
        } catch {
            coreUpdateState.checking = false
            coreUpdateState.checkedOnce = true
            if !silent {
                coreUpdateState.error = error.localizedDescription
                showToast("检查内核更新失败：\(error.localizedDescription)")
            }
        }
    }

    func applyAvailableCoreUpdate() {
        guard !previewMode,
              let info = coreUpdateState.available,
              !coreUpdateState.upgrading,
              !coreUpdateState.rollingBack else {
            return
        }
        guard let trustedKeys = CoreUpdater.loadBundledTrustedKeysText() else {
            coreUpdateState.error = CoreUpdaterError.missingTrustedPublicKey.localizedDescription
            return
        }

        activeCoreDownloadHandle?.cancel()
        coreUpdateState.upgrading = true
        coreUpdateState.progress = 0
        coreUpdateState.stageMessage = "正在下载签名内核包…"
        coreUpdateState.error = nil

        let proxyPort = effectiveProxyPortForNetwork
        activeCoreDownloadHandle = CoreUpdater.startDownloadAndStage(
            info: info,
            dataDir: dataDir,
            trustedKeysText: trustedKeys,
            proxyPort: proxyPort,
            onProgress: { [weak self] ratio in
                Task { @MainActor [weak self] in
                    guard let self, self.coreUpdateState.upgrading else { return }
                    self.coreUpdateState.progress = ratio
                    if ratio >= 0.99 {
                        self.coreUpdateState.stageMessage = "正在校验 SHA-256 与 Ed25519 数字签名…"
                    }
                }
            },
            onFinish: { [weak self] result in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    self.activeCoreDownloadHandle = nil
                    switch result {
                    case .success(let staged):
                        await self.installStagedCorePackage(staged, info: info)
                    case .failure(let error):
                        self.coreUpdateState.upgrading = false
                        self.coreUpdateState.progress = nil
                        self.coreUpdateState.stageMessage = nil
                        let nsError = error as NSError
                        if nsError.domain == NSURLErrorDomain && nsError.code == NSURLErrorCancelled {
                            return
                        }
                        self.coreUpdateState.error = error.localizedDescription
                    }
                }
            }
        )
    }

    func cancelCoreUpdateDownload() {
        activeCoreDownloadHandle?.cancel()
        activeCoreDownloadHandle = nil
        coreUpdateState.upgrading = false
        coreUpdateState.progress = nil
        coreUpdateState.stageMessage = nil
    }

    private func installStagedCorePackage(_ staged: StagedCorePackage, info: CoreUpdateInfo) async {
        defer {
            try? FileManager.default.removeItem(at: staged.stagingDir)
            coreUpdateState.upgrading = false
            coreUpdateState.progress = nil
            coreUpdateState.stageMessage = nil
        }

        let isService = status.mode == "service" && status.privileged
        let previousPid = status.daemonPid
        let allowRollback = liveDaemonBuild > 0 && staged.verifiedBuild < liveDaemonBuild

        do {
            if isService {
                coreUpdateState.stageMessage = "正在免密热切换 Service Mode 内核…"
                let coreDirPath = resolvedCoreDirectory()?.path ?? ""
                do {
                    _ = try await client.selfUpgradeService(
                        appDaemonBin: staged.binaryURL.path,
                        appSigPath: staged.sigURL.path,
                        appCoreDir: coreDirPath,
                        allowRollback: allowRollback
                    )
                } catch let err as DaemonClientError where err.apiCode == "trust_not_enrolled" || (allowRollback && err.apiCode == "downgrade_rejected") {
                    guard let coreDir = resolvedCoreDirectory() else { throw err }
                    let pubKeyPath = Bundle.main.resourceURL?.appendingPathComponent("egresscoped.pub").path
                    let scripts = try await client.getServiceScripts(
                        appDaemonBin: staged.binaryURL.path,
                        appCoreDir: coreDir.path,
                        appPubKeyPath: (pubKeyPath.map { FileManager.default.isReadableFile(atPath: $0) } == true) ? pubKeyPath : nil,
                        dataDir: dataDir,
                        ownerUID: Int(getuid()),
                        ownerGID: Int(getgid()),
                        ipcPort: ipcPort
                    )
                    coreUpdateState.stageMessage = "正在请求管理员授权完成首次签名信任注册…"
                    try runAdminShellScript(scripts.installScript)
                }

                // Keep user-mode override clean when Service Mode owns the active core.
                try? FileManager.default.removeItem(at: userCoreOverrideDir)

                if await waitForDaemonSwap(previousPid: previousPid, expectPrivileged: true) {
                    await refreshAll()
                    await refreshServiceBinaryMismatchNow()
                    coreUpdateState.available = nil
                    coreUpdateState.upToDate = true
                    coreUpdateState.error = nil
                    errorBanner = nil
                    showToast("内核已免密热更至 Mihomo \(info.mihomoVersion)")
                    return
                }
                throw NSError(
                    domain: "EgresscopeCoreUpdate",
                    code: 1,
                    userInfo: [NSLocalizedDescriptionKey: "内核热更后等待后台守护进程重连超时，请检查 /Library/Logs/egresscope-daemon.err.log"]
                )
            } else {
                coreUpdateState.stageMessage = "正在安装并重启 User Mode 内核…"
                let fm = FileManager.default
                let overrideDir = userCoreOverrideDir
                try fm.createDirectory(at: overrideDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
                let dstBin = overrideDir.appendingPathComponent("egresscoped")
                let dstSig = overrideDir.appendingPathComponent("egresscoped.sig")
                if fm.fileExists(atPath: dstBin.path) { try fm.removeItem(at: dstBin) }
                if fm.fileExists(atPath: dstSig.path) { try fm.removeItem(at: dstSig) }
                try fm.copyItem(at: staged.binaryURL, to: dstBin)
                try fm.copyItem(at: staged.sigURL, to: dstSig)
                try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: dstBin.path)

                try? await client.shutdownDaemon()
                spawnedDaemon?.terminate()
                spawnedDaemon = nil
                connected = false
                client.reset()
                try? await Task.sleep(for: .milliseconds(250))

                await connectOrStartDaemon()
                if connected {
                    coreUpdateState.available = nil
                    coreUpdateState.upToDate = true
                    coreUpdateState.error = nil
                    errorBanner = nil
                    showToast("内核已热更至 Mihomo \(info.mihomoVersion)")
                    return
                }
                throw NSError(
                    domain: "EgresscopeCoreUpdate",
                    code: 2,
                    userInfo: [NSLocalizedDescriptionKey: "User Mode 内核重启失败，请尝试回退内置内核"]
                )
            }
        } catch {
            coreUpdateState.error = error.localizedDescription
            errorBanner = "内核热更失败：\(error.localizedDescription)"
            if !connected {
                await connectOrStartDaemon()
            }
        }
    }

    func rollbackToBundledCore() async {
        guard !previewMode, !coreUpdateState.upgrading, !coreUpdateState.rollingBack else { return }
        guard let bundledBin = bundledDaemonBinary() else {
            coreUpdateState.error = "未找到 App 内置 egresscoped 内核文件"
            return
        }

        coreUpdateState.rollingBack = true
        coreUpdateState.error = nil
        coreUpdateState.stageMessage = "正在回退至 App 内置内核…"
        defer {
            coreUpdateState.rollingBack = false
            coreUpdateState.stageMessage = nil
        }

        let isService = status.mode == "service" && status.privileged
        let previousPid = status.daemonPid

        do {
            try? FileManager.default.removeItem(at: userCoreOverrideDir)

            if isService {
                guard let coreDir = resolvedCoreDirectory(),
                      let sigURL = Bundle.main.resourceURL?.appendingPathComponent("egresscoped.sig"),
                      FileManager.default.isReadableFile(atPath: sigURL.path) else {
                    throw NSError(
                        domain: "EgresscopeCoreRollback",
                        code: 1,
                        userInfo: [NSLocalizedDescriptionKey: "缺少 App 内置内核签名文件（egresscoped.sig），无法执行免密回退"]
                    )
                }

                do {
                    _ = try await client.selfUpgradeService(
                        appDaemonBin: bundledBin.path,
                        appSigPath: sigURL.path,
                        appCoreDir: coreDir.path,
                        allowRollback: true
                    )
                } catch let err as DaemonClientError where err.apiCode == "downgrade_rejected" || err.apiCode == "trust_not_enrolled" {
                    let pubKeyPath = Bundle.main.resourceURL?.appendingPathComponent("egresscoped.pub").path
                    let scripts = try await client.getServiceScripts(
                        appDaemonBin: bundledBin.path,
                        appCoreDir: coreDir.path,
                        appPubKeyPath: (pubKeyPath.map { FileManager.default.isReadableFile(atPath: $0) } == true) ? pubKeyPath : nil,
                        dataDir: dataDir,
                        ownerUID: Int(getuid()),
                        ownerGID: Int(getgid()),
                        ipcPort: ipcPort
                    )
                    coreUpdateState.stageMessage = "当前运行内核版本较旧，正在请求管理员授权完成回退…"
                    try runAdminShellScript(scripts.installScript)
                }

                if await waitForDaemonSwap(previousPid: previousPid, expectPrivileged: true) {
                    await refreshAll()
                    await refreshServiceBinaryMismatchNow()
                    coreUpdateState.available = nil
                    coreUpdateState.upToDate = false
                    coreUpdateState.error = nil
                    errorBanner = nil
                    showToast("已免密回退至内置内核 \(bundledCoreBaseline.mihomoVersion)")
                    return
                }
                throw NSError(
                    domain: "EgresscopeCoreRollback",
                    code: 2,
                    userInfo: [NSLocalizedDescriptionKey: "回退内核后等待后台服务重连超时"]
                )
            } else {
                try? await client.shutdownDaemon()
                spawnedDaemon?.terminate()
                spawnedDaemon = nil
                connected = false
                client.reset()
                try? await Task.sleep(for: .milliseconds(250))

                await connectOrStartDaemon()
                if connected {
                    coreUpdateState.available = nil
                    coreUpdateState.upToDate = false
                    coreUpdateState.error = nil
                    errorBanner = nil
                    showToast("已回退至内置内核 \(bundledCoreBaseline.mihomoVersion)")
                    return
                }
                throw NSError(
                    domain: "EgresscopeCoreRollback",
                    code: 3,
                    userInfo: [NSLocalizedDescriptionKey: "重启内置 User Mode 内核失败"]
                )
            }
        } catch {
            coreUpdateState.error = error.localizedDescription
            errorBanner = "回退内置内核失败：\(error.localizedDescription)"
            if !connected {
                await connectOrStartDaemon()
            }
        }
    }

    private func waitForDaemonSwap(previousPid: Int, expectPrivileged: Bool) async -> Bool {
        connected = false
        client.reset()
        lastVerifiedServiceKey = nil

        for _ in 0..<50 {
            try? await Task.sleep(for: .milliseconds(150))
            if await tryAttachRunningDaemon(),
               let st = try? await client.getStatus() {
                if (!expectPrivileged || st.privileged) && (previousPid <= 0 || st.daemonPid != previousPid) {
                    applyStatus(st)
                    return true
                }
            }
        }
        return false
    }
}
