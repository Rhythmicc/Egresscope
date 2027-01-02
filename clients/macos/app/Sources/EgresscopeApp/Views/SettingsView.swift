import AppKit
import SwiftUI
import UniformTypeIdentifiers

struct SettingsView: View {
    @EnvironmentObject private var appState: AppState
    @AppStorage(AppDockPolicy.defaultsKey) private var showInDock: Bool = false
    @AppStorage(MenuBarDisplayStyle.defaultsKey) private var menuBarStyleRaw: String = MenuBarDisplayStyle.iconAndSpeed.rawValue
    @FocusState private var focusedField: SettingsField?
    @State private var draftPort: String = "7890"
    @State private var draftController: String = "127.0.0.1:9090"
    @State private var draftAllowLan: Bool = false
    @State private var draftLogLevel: String = "info"
    @State private var draftTunStack: String = "mixed"
    @State private var synced: Bool = false

    private enum SettingsField { case port, controller }

    var body: some View {
        ScrollView {
            VStack(spacing: 14) {
                serviceModeCard
                networkTakeoverCard
                coreConfigCard
                agentAccessCard
                geoIPCard
                coreEngineUpdateCard
                softwareUpdateCard
                runtimeInfoCard
            }
            .padding(.top, 6)
            .frame(maxWidth: EgressTheme.contentWidth)
            .padding(.horizontal, EgressTheme.inset)
            .padding(.bottom, EgressTheme.inset)
            .frame(maxWidth: .infinity)
        }
        .egressScrollEdgeEffect()
        .onAppear {
            syncDraftFromState()
            appState.refreshAgentIntegrationStatus()
        }
        .onChange(of: appState.status.settings) { _, _ in
            syncDraftFromState()
        }
    }

    private var serviceModeCard: some View {
        WorkspaceCard(inset: 20, radius: 20) {
            HStack(alignment: .center, spacing: 12) {
                FeatureIcon(
                    symbol: appState.status.privileged ? "lock.open.fill" : "lock.shield",
                    tone: appState.status.privileged ? .green : .orange,
                    size: 40
                )
                Text("Service Mode")
                    .font(.system(size: 18, weight: .semibold, design: .rounded))
                    .foregroundStyle(EgressTheme.primaryText)
                StatusPill(
                    label: appState.status.privileged ? "已授权" : "未授权",
                    symbol: appState.status.privileged ? "checkmark.circle.fill" : "exclamationmark.circle",
                    tone: appState.status.privileged ? .green : .orange
                )
                if appState.serviceNeedsUpgrade {
                    StatusPill(
                        label: "待升级",
                        symbol: "arrow.triangle.2.circlepath",
                        tone: .orange
                    )
                }

                Spacer(minLength: 10)

                GlassCluster(spacing: 8) {
                    if appState.serviceNeedsUpgrade {
                        Button("升级服务") {
                            Task { await appState.installServiceMode(enableTUNAfterward: appState.status.settings.tunEnabled) }
                        }
                        .primaryGlassButton()
                    }
                    if appState.status.privileged || appState.status.serviceInstalled {
                        Button("卸载服务") {
                            Task { await appState.uninstallServiceMode() }
                        }
                        .secondaryGlassButton(destructive: true)
                    }
                    if !appState.status.privileged {
                        Button("安装服务") {
                            Task { await appState.installServiceMode(enableTUNAfterward: false) }
                        }
                        .primaryGlassButton()
                    }
                }
            }
        }
    }

    private var networkTakeoverCard: some View {
        WorkspaceCard(inset: 20, radius: 20) {
            VStack(alignment: .leading, spacing: 14) {
                SectionHeading(title: "流量接管")

                settingRow("系统代理") {
                    Toggle("系统代理", isOn: Binding(
                        get: { appState.status.proxyRunning && appState.status.settings.systemProxy },
                        set: { enabled in Task { await appState.setSystemProxy(enabled) } }
                    ))
                    .toggleStyle(.egressSwitch(showsLabel: false))
                }

                if !appState.status.sysproxyServices.isEmpty {
                    settingRow("生效网卡") {
                        Text(appState.status.sysproxyServices.joined(separator: "、"))
                            .font(.subheadline)
                            .foregroundStyle(EgressTheme.secondaryText)
                            .multilineTextAlignment(.trailing)
                    }
                }

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                settingRow("TUN 虚拟网卡") {
                    HStack(spacing: 8) {
                        if !appState.status.privileged {
                            Image(systemName: "lock.fill")
                                .font(.caption)
                                .foregroundStyle(.orange)
                        }
                        Toggle("TUN 虚拟网卡", isOn: Binding(
                            get: { appState.status.proxyRunning && appState.status.settings.tunEnabled },
                            set: { enabled in Task { await appState.setTUNEnabled(enabled) } }
                        ))
                        .toggleStyle(.egressSwitch(showsLabel: false))
                    }
                }

                settingRow("协议栈") {
                    EgressMenuPicker(
                        title: "协议栈",
                        selection: $draftTunStack,
                        options: [
                            EgressPickerOption("Mixed", value: "mixed"),
                            EgressPickerOption("System", value: "system"),
                            EgressPickerOption("gVisor", value: "gvisor"),
                        ]
                    )
                    .frame(width: 170)
                }

                settingRow("网卡状态") {
                    let dev = appState.status.tunDevice.isEmpty ? "utun" : appState.status.tunDevice
                    let tunLabel: String = {
                        if appState.status.tunInterfaceActive {
                            if appState.status.tunScope == "tailscale" {
                                return "\(dev) 仅 Tailscale 组网"
                            }
                            if appState.status.gatewayActive {
                                return "\(dev) 全局代理 + 局域网网关"
                            }
                            return "\(dev) 全局代理"
                        }
                        return appState.status.settings.tunEnabled && appState.status.running ? "启动失败" : "未激活"
                    }()
                    let tunTone: Color = {
                        if appState.status.tunInterfaceActive {
                            return appState.status.tunScope == "tailscale" ? EgressTheme.teal : .green
                        }
                        return appState.status.settings.tunEnabled && appState.status.running ? .red : EgressTheme.secondaryText
                    }()
                    StatusPill(
                        label: tunLabel,
                        symbol: appState.status.tunInterfaceActive ? "checkmark.shield.fill" : "shield.slash",
                        tone: tunTone
                    )
                }

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                settingRow("局域网网关（Gateway Mode）") {
                    HStack(spacing: 10) {
                        StatusPill(
                            label: appState.status.gatewayActive
                                ? "已开启 · \(appState.status.lanIp.isEmpty ? "53 端口就绪" : appState.status.lanIp)"
                                : "未开启",
                            symbol: appState.status.gatewayActive ? "wifi.router" : "network.slash",
                            tone: appState.status.gatewayActive ? .green : EgressTheme.secondaryText
                        )
                        Button {
                            withAnimation(.easeOut(duration: 0.14)) {
                                appState.selectedTab = .gateway
                            }
                            if appState.connected {
                                Task { await appState.refreshGatewayDevices() }
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Text("前往「网关」管理")
                                Image(systemName: "chevron.right")
                                    .font(.caption2.weight(.semibold))
                            }
                        }
                        .secondaryGlassButton()
                        .controlSize(.small)
                    }
                }

                if !appState.status.privileged && appState.status.proxyRunning && appState.status.settings.systemProxy && appState.status.settings.tailscale.enabled {
                    settingRow("User Mode 组网") {
                        Text("已通过系统代理转发 100.64.0.0/10 浏览器流量；终端直连与 ICMP 需安装 Service Mode。")
                            .font(.caption)
                            .foregroundStyle(EgressTheme.secondaryText)
                            .multilineTextAlignment(.trailing)
                    }
                }

                if appState.status.externalTailscaleDetected && !appState.status.settings.tailscale.enabled {
                    settingRow("Tailscale 共存") {
                        Text("已检测到系统官方 Tailscale（\(appState.status.externalTailscaleIface)），TUN 已自动放行 100.64.0.0/10")
                            .font(.caption)
                            .foregroundStyle(EgressTheme.secondaryText)
                            .multilineTextAlignment(.trailing)
                    }
                }
            }
        }
    }

    private var coreConfigCard: some View {
        WorkspaceCard(inset: 20, radius: 20) {
            VStack(alignment: .leading, spacing: 14) {
                HStack {
                    SectionHeading(title: "内核网络")
                    Spacer()
                    GlassCluster(spacing: 8) {
                        Button(appState.status.proxyRunning ? "停止代理" : "启动代理") {
                            Task { await appState.toggleCoreRunning() }
                        }
                        .secondaryGlassButton()
                        .disabled(!appState.connected)

                        Button("应用") {
                            Task { await commitDraftSettings() }
                        }
                        .primaryGlassButton()
                        .disabled(!appState.connected)
                    }
                }

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                settingRow("在程序坞中显示图标") {
                    Toggle("在程序坞中显示图标", isOn: Binding(
                        get: { showInDock },
                        set: { next in
                            showInDock = next
                            AppDockPolicy.apply(next)
                        }
                    ))
                    .toggleStyle(.egressSwitch(showsLabel: false))
                }

                settingRow("菜单栏显示样式") {
                    EgressMenuPicker(
                        title: "菜单栏显示样式",
                        selection: $menuBarStyleRaw,
                        options: MenuBarDisplayStyle.allCases.map {
                            EgressPickerOption($0.title, value: $0.rawValue)
                        }
                    )
                    .frame(width: 196)
                }

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                settingRow("混合端口") {
                    egressTextField("7890", text: $draftPort, field: .port)
                        .frame(width: 120)
                }

                settingRow("局域网共享") {
                    Toggle("局域网共享", isOn: $draftAllowLan)
                        .toggleStyle(.egressSwitch(showsLabel: false))
                }

                settingRow("控制器地址") {
                    egressTextField("127.0.0.1:9090", text: $draftController, field: .controller)
                        .frame(width: 210)
                }

                settingRow("日志级别") {
                    EgressMenuPicker(
                        title: "日志级别",
                        selection: $draftLogLevel,
                        options: [
                            EgressPickerOption("Silent", value: "silent"),
                            EgressPickerOption("Error", value: "error"),
                            EgressPickerOption("Warning", value: "warning"),
                            EgressPickerOption("Info", value: "info"),
                            EgressPickerOption("Debug", value: "debug"),
                        ]
                    )
                    .frame(width: 150)
                }
            }
        }
    }

    private var agentAccessCard: some View {
        let agent = appState.status.settings.agent
        let installed = appState.agentIntegrationInstalled

        return WorkspaceCard(inset: 20, radius: 20) {
            VStack(alignment: .leading, spacing: 14) {
                HStack(alignment: .center, spacing: 12) {
                    FeatureIcon(
                        symbol: "sparkles",
                        tone: agent.enabled ? EgressTheme.accent : EgressTheme.secondaryText,
                        size: 40
                    )
                    Text("AI Agent 接入")
                        .font(.system(size: 18, weight: .semibold, design: .rounded))
                        .foregroundStyle(EgressTheme.primaryText)
                    StatusPill(
                        label: !agent.enabled ? "已关闭" : (installed ? "已就绪" : "待安装"),
                        symbol: !agent.enabled ? "pause.circle" : (installed ? "checkmark.circle.fill" : "terminal"),
                        tone: !agent.enabled ? EgressTheme.secondaryText : (installed ? .green : EgressTheme.teal)
                    )

                    Spacer(minLength: 10)

                    GlassCluster(spacing: 8) {
                        Button("复制 MCP 配置") {
                            appState.copyLocalMCPConfig()
                        }
                        .secondaryGlassButton()

                        Button {
                            Task { await appState.installAgentIntegration() }
                        } label: {
                            if appState.installingAgentIntegration {
                                ProgressView()
                                    .controlSize(.small)
                                    .frame(width: 56)
                            } else {
                                Text(installed ? "同步 Skill" : "安装 CLI & Skill")
                            }
                        }
                        .primaryGlassButton()
                        .disabled(appState.installingAgentIntegration)
                    }
                }

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                settingRow("允许 AI Agent 接入") {
                    Toggle("允许 AI Agent 接入", isOn: Binding(
                        get: { agent.enabled },
                        set: { enabled in Task { await appState.setAgentEnabled(enabled) } }
                    ))
                    .toggleStyle(.egressSwitch(showsLabel: false))
                    .disabled(!appState.connected)
                }

                settingRow("防断网自动回滚") {
                    Toggle("防断网自动回滚", isOn: Binding(
                        get: { agent.autoRollback },
                        set: { enabled in Task { await appState.setAgentAutoRollback(enabled) } }
                    ))
                    .toggleStyle(.egressSwitch(showsLabel: false))
                    .disabled(!appState.connected || !agent.enabled)
                }

                settingRow("允许高危变更") {
                    Toggle("允许高危变更", isOn: Binding(
                        get: { agent.allowHighRisk },
                        set: { enabled in Task { await appState.setAgentAllowHighRisk(enabled) } }
                    ))
                    .toggleStyle(.egressSwitch(showsLabel: false))
                    .disabled(!appState.connected || !agent.enabled)
                }
            }
        }
    }

    private static let geoDateFormatter: DateFormatter = {
        let df = DateFormatter()
        df.dateFormat = "yyyy-MM-dd HH:mm"
        return df
    }()

    private var geoIPCard: some View {
        let geoip = appState.status.geoip
        return WorkspaceCard(inset: 20, radius: 20) {
            VStack(alignment: .leading, spacing: 14) {
                HStack(spacing: 10) {
                    SectionHeading(title: "GeoIP 数据库")
                    StatusPill(
                        label: geoip.available ? "已就绪" : "未安装",
                        symbol: geoip.available ? "checkmark.circle.fill" : "exclamationmark.circle",
                        tone: geoip.available ? .green : .orange
                    )
                    Spacer(minLength: 10)
                    GlassCluster(spacing: 8) {
                        Button("导入") {
                            openGeoIPPicker()
                        }
                        .secondaryGlassButton()
                        .disabled(!appState.connected || appState.updatingGeoIP)

                        Button {
                            Task { await appState.updateGeoIP() }
                        } label: {
                            if appState.updatingGeoIP {
                                ProgressView()
                                    .controlSize(.small)
                                    .frame(width: 28)
                            } else {
                                Text("更新")
                            }
                        }
                        .primaryGlassButton()
                        .disabled(!appState.connected || appState.updatingGeoIP)
                    }
                }

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                settingRow("数据文件") {
                    HStack(spacing: 8) {
                        Text(geoip.available ? "\(geoip.fileName) · \(ByteCountFormatter.string(fromByteCount: geoip.size, countStyle: .file))" : "未安装")
                            .font(.system(size: 13, design: .monospaced))
                            .foregroundStyle(EgressTheme.secondaryText)
                        if geoip.available, !geoip.path.isEmpty {
                            Button {
                                revealInFinder(path: geoip.path)
                            } label: {
                                Image(systemName: "folder")
                            }
                            .secondaryGlassButton()
                            .controlSize(.small)
                            .help("在 Finder 中显示")
                        }
                    }
                }

                settingRow("更新时间") {
                    Text(geoip.updatedAt.map { Self.geoDateFormatter.string(from: $0) } ?? "-")
                        .font(.system(size: 13, design: .monospaced))
                        .foregroundStyle(EgressTheme.secondaryText)
                }

                settingRow("自动更新") {
                    Toggle("自动更新", isOn: Binding(
                        get: { appState.status.settings.geoAutoUpdate },
                        set: { enabled in Task { await appState.setGeoAutoUpdate(enabled) } }
                    ))
                    .toggleStyle(.egressSwitch(showsLabel: false))
                    .disabled(!appState.connected)
                }

                if appState.status.settings.geoAutoUpdate {
                    settingRow("更新周期") {
                        let interval = appState.status.settings.geoUpdateInterval
                        let options: [EgressPickerOption<Int>] = {
                            var items = [
                                EgressPickerOption("12 小时", value: 12),
                                EgressPickerOption("24 小时", value: 24),
                                EgressPickerOption("72 小时", value: 72),
                                EgressPickerOption("7 天", value: 168),
                            ]
                            if ![12, 24, 72, 168].contains(interval) {
                                items.append(EgressPickerOption("\(interval) 小时", value: interval))
                            }
                            return items
                        }()
                        EgressMenuPicker(
                            title: "更新周期",
                            selection: Binding(
                                get: { interval },
                                set: { hours in Task { await appState.setGeoUpdateInterval(hours) } }
                            ),
                            options: options
                        )
                        .frame(width: 150)
                        .disabled(!appState.connected)
                    }
                }
            }
        }
    }

    private func openGeoIPPicker() {
        NSApp.activate(ignoringOtherApps: true)
        let panel = NSOpenPanel()
        panel.canChooseFiles = true
        panel.canChooseDirectories = false
        panel.allowsMultipleSelection = false
        panel.title = "选择 GeoIP 数据库"
        var types: [UTType] = [UTType(filenameExtension: "metadb"), UTType(filenameExtension: "mmdb")].compactMap { $0 }
        if types.isEmpty {
            types = [.data]
        }
        panel.allowedContentTypes = types
        if panel.runModal() == .OK, let url = panel.url {
            Task { await appState.importGeoIP(fileURL: url) }
        }
    }

    private func revealInFinder(path: String) {
        guard FileManager.default.fileExists(atPath: path) else {
            appState.errorBanner = "文件或目录不存在：\(path)"
            return
        }
        NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
    }

    private var coreEngineUpdateCard: some View {
        let coreUpd = appState.coreUpdateState
        let baseline = appState.bundledCoreBaseline
        let liveCore = appState.status.coreVersion.trimmingCharacters(in: .whitespacesAndNewlines)
        let currentCoreLabel = liveCore.isEmpty ? baseline.mihomoVersion : liveCore
        let isHotUpgraded = appState.isRunningHotUpgradedCore
        let liveBuild = appState.liveDaemonBuild
        let subtitleLine: String = {
            let buildLabel = liveBuild > 0 ? "Build \(liveBuild)" : (appState.status.daemonVersion.isEmpty ? "-" : appState.status.daemonVersion)
            if isHotUpgraded {
                return "当前 \(currentCoreLabel) · 内置基线 \(baseline.mihomoVersion) · \(buildLabel)"
            }
            return "当前 \(currentCoreLabel) · \(buildLabel) · \(AppUpdater.hostArchLabel)"
        }()
        let busy = coreUpd.checking || coreUpd.upgrading || coreUpd.rollingBack

        return WorkspaceCard(inset: 20, radius: 20) {
            VStack(alignment: .leading, spacing: 14) {
                HStack(alignment: .center, spacing: 12) {
                    FeatureIcon(
                        symbol: coreUpd.available != nil ? "arrow.triangle.2.circlepath.circle.fill" : "cpu.fill",
                        tone: coreUpd.available != nil ? EgressTheme.accent : (coreUpd.error != nil ? .orange : (isHotUpgraded ? EgressTheme.teal : .green)),
                        size: 40
                    )
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 8) {
                            Text("Mihomo 内核")
                                .font(.system(size: 18, weight: .semibold, design: .rounded))
                                .foregroundStyle(EgressTheme.primaryText)
                            if let avail = coreUpd.available {
                                StatusPill(
                                    label: "可升级 \(avail.mihomoVersion)",
                                    symbol: "sparkles",
                                    tone: EgressTheme.accent
                                )
                            } else if isHotUpgraded {
                                StatusPill(
                                    label: "已热更",
                                    symbol: "bolt.shield.fill",
                                    tone: EgressTheme.teal
                                )
                            } else if coreUpd.upToDate {
                                StatusPill(
                                    label: "已是最新",
                                    symbol: "checkmark.circle.fill",
                                    tone: .green
                                )
                            } else if coreUpd.error != nil {
                                StatusPill(
                                    label: "检查失败",
                                    symbol: "exclamationmark.triangle",
                                    tone: .orange
                                )
                            }
                        }
                        Text(subtitleLine)
                            .font(.system(size: 12.5, design: .monospaced))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }

                    Spacer(minLength: 10)

                    GlassCluster(spacing: 8) {
                        if isHotUpgraded {
                            Button {
                                Task { await appState.rollbackToBundledCore() }
                            } label: {
                                if coreUpd.rollingBack {
                                    HStack(spacing: 6) {
                                        ProgressView()
                                            .controlSize(.small)
                                        Text("回退中…")
                                    }
                                } else {
                                    Text("回退内置")
                                }
                            }
                            .secondaryGlassButton()
                            .disabled(busy || !appState.connected)
                        }

                        if coreUpd.available != nil {
                            Button {
                                Task { await appState.checkForCoreUpdates(silent: false) }
                            } label: {
                                if coreUpd.checking {
                                    HStack(spacing: 6) {
                                        ProgressView()
                                            .controlSize(.small)
                                        Text("检查中…")
                                    }
                                } else {
                                    Text("检查内核")
                                }
                            }
                            .secondaryGlassButton()
                            .disabled(busy)
                        } else {
                            Button {
                                Task { await appState.checkForCoreUpdates(silent: false) }
                            } label: {
                                if coreUpd.checking {
                                    HStack(spacing: 6) {
                                        ProgressView()
                                            .controlSize(.small)
                                        Text("检查中…")
                                    }
                                } else {
                                    Text("检查内核")
                                }
                            }
                            .primaryGlassButton()
                            .disabled(busy)
                        }
                    }
                }

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                settingRow("内核通道") {
                    EgressMenuPicker(
                        title: "内核通道",
                        selection: Binding(
                            get: { appState.coreUpdateChannel.rawValue },
                            set: { raw in
                                if let ch = CoreUpdateChannel(rawValue: raw) {
                                    appState.coreUpdateChannel = ch
                                }
                            }
                        ),
                        options: CoreUpdateChannel.allCases.map {
                            EgressPickerOption($0.title, value: $0.rawValue)
                        }
                    )
                    .frame(width: 170)
                    .disabled(busy)
                }

                if let avail = coreUpd.available {
                    VStack(alignment: .leading, spacing: 10) {
                        HStack(alignment: .center, spacing: 8) {
                            Text("Mihomo \(avail.mihomoVersion)")
                                .font(.system(size: 13.5, weight: .semibold, design: .monospaced))
                                .foregroundStyle(EgressTheme.primaryText)
                            if avail.assetSizeBytes > 0 {
                                Text(ByteCountFormatter.string(fromByteCount: avail.assetSizeBytes, countStyle: .file))
                                    .font(.system(size: 12, design: .monospaced))
                                    .foregroundStyle(EgressTheme.secondaryText)
                            }
                            StatusPill(
                                label: "Ed25519 免密签名",
                                symbol: "checkmark.shield.fill",
                                tone: EgressTheme.teal
                            )
                            Spacer(minLength: 4)
                        }

                        if coreUpd.upgrading {
                            HStack(spacing: 10) {
                                ProgressView(value: coreUpd.progress ?? 0)
                                    .progressViewStyle(.linear)
                                    .tint(EgressTheme.accent)
                                Text(coreUpd.stageMessage ?? "\(Int(((coreUpd.progress ?? 0) * 100).rounded()))%")
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(EgressTheme.secondaryText)
                                    .lineLimit(1)
                                if (coreUpd.progress ?? 0) < 0.99 {
                                    Button("取消") {
                                        appState.cancelCoreUpdateDownload()
                                    }
                                    .secondaryGlassButton(destructive: true)
                                    .controlSize(.small)
                                }
                            }
                        }

                        HStack(spacing: 8) {
                            Button(coreUpd.upgrading ? "正在热更…" : (appState.status.privileged ? "免密热更内核" : "热更内核")) {
                                appState.applyAvailableCoreUpdate()
                            }
                            .primaryGlassButton()
                            .disabled(busy || !appState.connected)

                            Button("发布页") {
                                NSWorkspace.shared.open(avail.htmlUrl)
                            }
                            .secondaryGlassButton()

                            Spacer(minLength: 0)
                        }
                    }
                    .padding(12)
                    .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .strokeBorder(EgressTheme.border, lineWidth: 1)
                    }
                } else if coreUpd.rollingBack, let msg = coreUpd.stageMessage {
                    HStack(spacing: 8) {
                        ProgressView()
                            .controlSize(.small)
                        Text(msg)
                            .font(.system(size: 12.5))
                            .foregroundStyle(EgressTheme.secondaryText)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                }

                if let err = coreUpd.error, !err.isEmpty {
                    HStack(spacing: 8) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.caption)
                            .foregroundStyle(.orange)
                        Text(err)
                            .font(.system(size: 12.5))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .textSelection(.enabled)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(Color.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                }
            }
        }
    }

    private var softwareUpdateCard: some View {
        let upd = appState.updateState
        let versionLine: String = {
            let buildSuffix = AppUpdater.currentBuild.isEmpty ? "" : " (\(AppUpdater.currentBuild))"
            let coreSuffix = appState.status.coreVersion.isEmpty ? "" : " · Mihomo \(appState.status.coreVersion)"
            return "当前版本 v\(AppUpdater.currentVersion)\(buildSuffix) · \(AppUpdater.hostArchLabel)\(coreSuffix)"
        }()
        let downloadedExists = upd.downloadedDMGPath.map { FileManager.default.fileExists(atPath: $0) } ?? false

        return WorkspaceCard(inset: 20, radius: 20) {
            VStack(alignment: .leading, spacing: 14) {
                HStack(alignment: .center, spacing: 12) {
                    FeatureIcon(
                        symbol: upd.available != nil ? "arrow.down.circle.fill" : "checkmark.seal.fill",
                        tone: upd.available != nil ? EgressTheme.accent : (upd.error != nil ? .orange : .green),
                        size: 40
                    )
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 8) {
                            Text("软件更新")
                                .font(.system(size: 18, weight: .semibold, design: .rounded))
                                .foregroundStyle(EgressTheme.primaryText)
                            if let avail = upd.available {
                                StatusPill(
                                    label: "发现新版本 v\(avail.versionName)",
                                    symbol: "sparkles",
                                    tone: EgressTheme.accent
                                )
                            } else if upd.upToDate {
                                StatusPill(
                                    label: "已是最新",
                                    symbol: "checkmark.circle.fill",
                                    tone: .green
                                )
                            } else if upd.error != nil {
                                StatusPill(
                                    label: "检查失败",
                                    symbol: "exclamationmark.triangle",
                                    tone: .orange
                                )
                            }
                        }
                        Text(versionLine)
                            .font(.system(size: 12.5, design: .monospaced))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }

                    Spacer(minLength: 10)

                    Button {
                        Task { await appState.checkForUpdates(silent: false) }
                    } label: {
                        if upd.checking {
                            HStack(spacing: 6) {
                                ProgressView()
                                    .controlSize(.small)
                                Text("检查中…")
                            }
                        } else {
                            Text("检查更新")
                        }
                    }
                    .primaryGlassButton()
                    .disabled(upd.checking || upd.downloading)
                }

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                settingRow("启动时自动检查更新") {
                    Toggle("启动时自动检查更新", isOn: Binding(
                        get: { appState.autoCheckUpdates },
                        set: { appState.autoCheckUpdates = $0 }
                    ))
                    .toggleStyle(.egressSwitch(showsLabel: false))
                }

                if let avail = upd.available {
                    Rectangle()
                        .fill(EgressTheme.divider)
                        .frame(height: 1)

                    VStack(alignment: .leading, spacing: 10) {
                        HStack(alignment: .center, spacing: 8) {
                            Text(avail.assetName)
                                .font(.system(size: 13, weight: .medium, design: .monospaced))
                                .foregroundStyle(EgressTheme.primaryText)
                                .lineLimit(1)
                                .truncationMode(.middle)
                            if avail.assetSizeBytes > 0 {
                                Text(ByteCountFormatter.string(fromByteCount: avail.assetSizeBytes, countStyle: .file))
                                    .font(.system(size: 12, design: .monospaced))
                                    .foregroundStyle(EgressTheme.secondaryText)
                            }
                            if avail.expectedSha256 != nil {
                                StatusPill(
                                    label: "SHA-256 校验",
                                    symbol: "checkmark.shield",
                                    tone: EgressTheme.teal
                                )
                            }
                            Spacer(minLength: 4)
                        }

                        if !avail.releaseNotes.isEmpty {
                            ScrollView(.vertical, showsIndicators: true) {
                                ReleaseNotesView(markdown: avail.releaseNotes)
                                    .padding(12)
                            }
                            .frame(maxHeight: 180)
                            .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                            .overlay {
                                RoundedRectangle(cornerRadius: 12, style: .continuous)
                                    .strokeBorder(EgressTheme.border, lineWidth: 1)
                            }
                        }

                        if upd.downloading {
                            HStack(spacing: 10) {
                                ProgressView(value: upd.downloadProgress ?? 0)
                                    .progressViewStyle(.linear)
                                    .tint(EgressTheme.accent)
                                Text("\(Int(((upd.downloadProgress ?? 0) * 100).rounded()))%")
                                    .font(.system(size: 12, weight: .semibold).monospacedDigit())
                                    .foregroundStyle(EgressTheme.secondaryText)
                                    .frame(width: 40, alignment: .trailing)
                                Button("取消") {
                                    appState.cancelUpdateDownload()
                                }
                                .secondaryGlassButton(destructive: true)
                                .controlSize(.small)
                            }
                        }

                        HStack(spacing: 8) {
                            if downloadedExists {
                                Button("打开安装包") {
                                    appState.openDownloadedUpdate()
                                }
                                .primaryGlassButton()

                                Button("在 Finder 中显示") {
                                    appState.revealDownloadedUpdate()
                                }
                                .secondaryGlassButton()
                            } else {
                                Button(upd.downloading ? "正在下载…" : "下载更新") {
                                    appState.downloadAvailableUpdate()
                                }
                                .primaryGlassButton()
                                .disabled(upd.downloading)

                                Button("浏览器下载") {
                                    NSWorkspace.shared.open(avail.downloadUrl)
                                }
                                .secondaryGlassButton()
                            }

                            Button("发布页") {
                                NSWorkspace.shared.open(avail.htmlUrl)
                            }
                            .secondaryGlassButton()

                            Spacer(minLength: 0)
                        }
                    }
                }

                if let err = upd.error, !err.isEmpty {
                    HStack(spacing: 8) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.caption)
                            .foregroundStyle(.orange)
                        Text(err)
                            .font(.system(size: 12.5))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .textSelection(.enabled)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(Color.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                }
            }
        }
    }

    private var runtimeInfoCard: some View {
        WorkspaceCard(inset: 20, radius: 20) {
            VStack(alignment: .leading, spacing: 12) {
                SectionHeading(title: "运行信息")

                settingRow("数据目录") {
                    HStack(spacing: 8) {
                        Text(appState.dataDir)
                            .font(.system(size: 13, design: .monospaced))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(1)
                            .truncationMode(.middle)
                        Button {
                            revealInFinder(path: appState.dataDir)
                        } label: {
                            Image(systemName: "folder")
                        }
                        .secondaryGlassButton()
                        .controlSize(.small)
                        .help("在 Finder 中显示")
                    }
                }

                settingRow("进程") {
                    Text("Daemon \(appState.status.daemonPid) · Mihomo \(appState.status.corePid) · \(appState.status.coreVersion.isEmpty ? "-" : appState.status.coreVersion)")
                        .font(.system(size: 13, design: .monospaced))
                        .foregroundStyle(EgressTheme.secondaryText)
                }
            }
        }
    }

    private func egressTextField(_ placeholder: String, text: Binding<String>, field: SettingsField) -> some View {
        let isFocused = focusedField == field
        return TextField(placeholder, text: text)
            .textFieldStyle(.plain)
            .font(.system(size: 13.5, design: .monospaced))
            .foregroundStyle(EgressTheme.primaryText)
            .focused($focusedField, equals: field)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .background(EgressTheme.elevatedSurface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(isFocused ? EgressTheme.accent : EgressTheme.controlBorder, lineWidth: isFocused ? 1.5 : 1)
            }
            .accessibilityLabel(placeholder)
    }

    private func settingRow<Trailing: View>(_ title: String, detail: String? = nil, @ViewBuilder trailing: () -> Trailing) -> some View {
        HStack(alignment: .center, spacing: 16) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.system(size: 15, weight: .medium))
                    .foregroundStyle(EgressTheme.primaryText)
                if let detail {
                    Text(detail)
                        .font(.system(size: 13))
                        .foregroundStyle(EgressTheme.secondaryText)
                }
            }
            Spacer(minLength: 12)
            trailing()
        }
    }

    private func syncDraftFromState() {
        let s = appState.status.settings
        draftPort = "\(s.mixedPort)"
        draftController = s.controllerAddr
        draftAllowLan = s.allowLan
        draftLogLevel = s.logLevel
        draftTunStack = s.tunStack
        synced = true
    }

    private func commitDraftSettings() async {
        guard synced else { return }
        do {
            let validated = try SettingsValidator.validate(portText: draftPort, controllerText: draftController)
            var next = appState.status.settings
            next.mixedPort = validated.mixedPort
            next.allowLan = draftAllowLan
            next.logLevel = draftLogLevel
            next.tunStack = draftTunStack
            next.controllerAddr = validated.controllerAddr
            await appState.applySettings(next, toastMessage: "内核设置已保存并生效")
        } catch {
            appState.errorBanner = error.localizedDescription
        }
    }
}
