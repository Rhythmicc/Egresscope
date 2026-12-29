import AppKit
import Charts
import SwiftUI

struct OverviewView: View {
    @EnvironmentObject private var appState: AppState
    @EnvironmentObject private var telemetry: TelemetryStore
    @Environment(\.colorScheme) private var colorScheme
    let addProfile: (ProfileSource) -> Void

    @State private var copiedEgressIP = false
    @State private var copiedLANIP = false

    private let gap: CGFloat = 14

    var body: some View {
        ScrollView(.vertical, showsIndicators: true) {
            VStack(spacing: gap) {
                if appState.serviceNeedsUpgrade {
                    WorkspaceCard(inset: 14, radius: 16) {
                        HStack(spacing: 10) {
                            Image(systemName: "arrow.triangle.2.circlepath.circle.fill")
                                .font(.title3)
                                .foregroundStyle(.orange)
                            Text(
                                appState.serviceUpgradeReasonIsBinaryHash
                                    ? "检测到 Service Mode 后台核心与当前应用不一致（\(appState.status.daemonVersion)），建议立即升级以同步最新改动。"
                                    : "检测到 Service Mode 后台版本过旧（\(appState.status.daemonVersion.isEmpty ? "旧版" : appState.status.daemonVersion)），建议立即升级以启用最新 TUN 与组网修复。"
                            )
                                .font(.subheadline)
                                .foregroundStyle(EgressTheme.primaryText)
                            Spacer(minLength: 8)
                            Button("升级后台服务") {
                                Task { await appState.installServiceMode(enableTUNAfterward: appState.status.settings.tunEnabled) }
                            }
                            .primaryGlassButton()
                        }
                    }
                }

                if let available = appState.updateState.available,
                   appState.updateState.dismissedBannerTag != available.tagName {
                    WorkspaceCard(inset: 14, radius: 16) {
                        HStack(spacing: 10) {
                            Image(systemName: "arrow.down.circle.fill")
                                .font(.title3)
                                .foregroundStyle(EgressTheme.accent)
                            Text("发现 Egresscope 新版本 v\(available.versionName)（当前 v\(AppUpdater.currentVersion)），可一键下载校验安装包。")
                                .font(.subheadline)
                                .foregroundStyle(EgressTheme.primaryText)
                            Spacer(minLength: 8)
                            Button("前往更新") {
                                appState.selectedTab = .settings
                            }
                            .primaryGlassButton()
                            Button {
                                appState.dismissOverviewUpdateBanner()
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(EgressTheme.secondaryText)
                                    .padding(6)
                            }
                            .buttonStyle(.plain)
                            .accessibilityLabel("稍后提醒")
                        }
                    }
                }

                // Row 1: Hero Status/Exit-IP (50%) + Upload (25%) + Download (25%)
                HStack(spacing: gap) {
                    heroConnectionCard
                        .frame(maxWidth: .infinity)
                    HStack(spacing: gap) {
                        TrafficSparklineCard(
                            title: "上传",
                            symbol: "arrow.up",
                            tint: EgressTheme.accent,
                            rate: telemetry.traffic.up,
                            total: telemetry.uploadTotal,
                            values: telemetry.trafficHistory.map { Double($0.up) }
                        )
                        .frame(maxWidth: .infinity)
                        TrafficSparklineCard(
                            title: "下载",
                            symbol: "arrow.down",
                            tint: Color(.sRGB, red: 0.14, green: 0.56, blue: 0.98, opacity: 1),
                            rate: telemetry.traffic.down,
                            total: telemetry.downloadTotal,
                            values: telemetry.trafficHistory.map { Double($0.down) }
                        )
                        .frame(maxWidth: .infinity)
                    }
                    .frame(maxWidth: .infinity)
                }
                .frame(height: 168)

                // Row 2: Outbound Mode Capsule (50%) + System Proxy (25%) + TUN (25%)
                HStack(spacing: gap) {
                    outboundModeCard
                        .frame(maxWidth: .infinity)
                    HStack(spacing: gap) {
                        let proxyOn = appState.status.proxyRunning
                        let sysProxyOn = proxyOn && appState.status.settings.systemProxy
                        let fullTunOn = proxyOn && appState.status.settings.tunEnabled
                        toggleCard(
                            title: "系统代理",
                            symbol: "shuffle",
                            isOn: sysProxyOn,
                            subtitle: sysProxyOn ? "已开启" : "已关闭"
                        ) { next in
                            Task { await appState.setSystemProxy(next) }
                        }
                        .frame(maxWidth: .infinity)

                        toggleCard(
                            title: "虚拟网卡",
                            symbol: "shield.lefthalf.filled",
                            isOn: fullTunOn,
                            subtitle: tunToggleSubtitle,
                            accentIcon: fullTunOn || (appState.status.tunInterfaceActive && appState.status.tunScope == "tailscale")
                        ) { next in
                            Task { await appState.setTUNEnabled(next) }
                        }
                        .frame(maxWidth: .infinity)
                    }
                    .frame(maxWidth: .infinity)
                }
                .frame(height: 58)

                // Row 3: 4 Equal Micro-Status Bento Cards
                HStack(spacing: gap) {
                    HStack(spacing: gap) {
                        lanIPCard.frame(maxWidth: .infinity)
                        profileCard.frame(maxWidth: .infinity)
                    }
                    .frame(maxWidth: .infinity)

                    HStack(spacing: gap) {
                        servicesCard.frame(maxWidth: .infinity)
                        memoryCard.frame(maxWidth: .infinity)
                    }
                    .frame(maxWidth: .infinity)
                }
                .frame(height: 138)

                // Row 4: Live Connections (~62%) + Strategy Groups (~38%)
                WeightedHStack(weights: [0.62, 0.38], spacing: gap) {
                    liveConnectionsCard
                    strategyGroupsCard
                }
            }
            .frame(maxWidth: 1280)
            .frame(maxWidth: .infinity)
            .padding(.horizontal, EgressTheme.inset)
            .padding(.top, 2)
            .padding(.bottom, 22)
        }
        .egressScrollEdgeEffect()
    }

    // MARK: - Row 1: Hero Connection Card

    private var tunToggleSubtitle: String {
        if appState.status.proxyRunning && appState.status.settings.tunEnabled {
            if appState.status.tunInterfaceActive {
                let dev = appState.status.tunDevice.isEmpty ? "utun" : appState.status.tunDevice
                if appState.status.tunScope == "tailscale" {
                    return "仅 Tailscale · \(dev)"
                }
                return "已开启 · \(dev)"
            }
            return "开启失败"
        }
        if appState.status.tunInterfaceActive && appState.status.tunScope == "tailscale" {
            let dev = appState.status.tunDevice.isEmpty ? "utun" : appState.status.tunDevice
            return "独立组网 · \(dev)"
        }
        return appState.status.privileged ? "已关闭" : "需授权"
    }

    private var heroConnectionCard: some View {
        let running = appState.status.running
        let proxyRunning = appState.status.proxyRunning
        let ts = appState.status.tailscale
        let tsEnabled = appState.status.settings.tailscale.enabled
        let tsConnected = tsEnabled && ts.state == "connected"
        let tsStandalone = !proxyRunning && running && tsEnabled
        let egress = appState.status.egress
        let dark = colorScheme == .dark
        let hasProxyIP = proxyRunning && !(egress?.ip.isEmpty ?? true)
        let tsIP = ts.selfPeer?.primaryIPv4 ?? ts.tailscaleIp
        let copyableValue = hasProxyIP ? (egress?.ip ?? "") : (tsConnected ? tsIP : "")
        let displayHeadline: String = {
            if proxyRunning {
                return hasProxyIP ? (egress?.ip ?? "") : "探测中..."
            }
            if tsConnected {
                return tsIP.isEmpty ? "Tailscale 已连接" : tsIP
            }
            if tsStandalone {
                return ts.state == "needs_login" ? "Tailscale 待登录" : "Tailscale 连接中..."
            }
            return "未连接"
        }()
        let flag = hasProxyIP ? EgressFormat.flagEmoji(for: egress?.countryCode ?? "") : (tsStandalone ? "🔗" : "🌐")
        let orgText: String = {
            if proxyRunning {
                if let org = egress?.org, !org.isEmpty { return org }
                if let node = appState.activeSelectedNodeName, !node.isEmpty { return node }
                return "—"
            }
            if tsConnected {
                return "未启用网络代理 · 公网直连"
            }
            if tsStandalone {
                return "仅运行 Tailscale 组网"
            }
            return "核心已停止"
        }()
        let statusBadgeText: String = {
            if proxyRunning { return "代理运行中" }
            if tsStandalone { return "代理已关闭" }
            return "已停止"
        }()
        let statusBadgeColor: Color = {
            if proxyRunning { return Color.green }
            if tsStandalone { return Color.secondary }
            return Color.orange
        }()

        return HStack(alignment: .center, spacing: 14) {
            VStack(alignment: .leading, spacing: 8) {
                // Top status row
                HStack(spacing: 8) {
                    Label("状态", systemImage: "waveform.path.ecg")
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)

                    HStack(spacing: 5) {
                        Circle()
                            .fill(Color.white)
                            .frame(width: 5.5, height: 5.5)
                        Text(statusBadgeText)
                            .font(.system(size: 11, weight: .semibold))
                    }
                    .foregroundStyle(.white)
                    .padding(.horizontal, 8.5)
                    .padding(.vertical, 2.5)
                    .background(
                        statusBadgeColor.opacity(dark ? 0.85 : 0.92),
                        in: Capsule()
                    )

                    if tsEnabled {
                        Button {
                            appState.selectedTab = .mesh
                        } label: {
                            HStack(spacing: 4) {
                                Circle()
                                    .fill(tsConnected ? Color.green : (ts.state == "needs_login" ? EgressTheme.accent : Color.orange))
                                    .frame(width: 5.5, height: 5.5)
                                Text(tsConnected ? "Tailscale 已连接" : (ts.state == "needs_login" ? "Tailscale 待登录" : "Tailscale"))
                                    .font(.system(size: 10.5, weight: .semibold))
                                    .foregroundStyle(tsConnected ? Color.green : EgressTheme.secondaryText)
                            }
                            .padding(.horizontal, 7.5)
                            .padding(.vertical, 2.5)
                            .background(
                                (tsConnected ? Color.green.opacity(0.12) : EgressTheme.bentoInsetSurface),
                                in: Capsule()
                            )
                        }
                        .buttonStyle(.plain)
                    }
                }

                // Middle exit IP (or standalone Tailscale IP) + flag + tags
                HStack(alignment: .center, spacing: 11) {
                    Text(flag)
                        .font(.system(size: 32))
                        .frame(width: 40, height: 40)
                        .background(EgressTheme.bentoInsetSurface, in: Circle())

                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 6) {
                            Button {
                                if !copyableValue.isEmpty {
                                    copyText(copyableValue)
                                    copiedEgressIP = true
                                    DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { copiedEgressIP = false }
                                }
                            } label: {
                                Text(copiedEgressIP ? "已复制 IP" : displayHeadline)
                                    .font(.system(size: 19, weight: .bold, design: .rounded).monospacedDigit())
                                    .foregroundStyle(EgressTheme.primaryText)
                                    .lineLimit(1)
                            }
                            .buttonStyle(.plain)

                            if proxyRunning {
                                Button {
                                    Task { await appState.refreshEgress() }
                                } label: {
                                    if appState.refreshingEgress {
                                        ProgressView().controlSize(.mini)
                                    } else {
                                        Image(systemName: "arrow.clockwise")
                                            .font(.system(size: 11, weight: .semibold))
                                            .foregroundStyle(EgressTheme.tertiaryText)
                                    }
                                }
                                .buttonStyle(.plain)
                                .accessibilityLabel("刷新出口 IP")
                            }
                        }

                        HStack(spacing: 5) {
                            if proxyRunning {
                                if let ispType = egress?.ispType, !ispType.isEmpty {
                                    Text(ispType)
                                        .font(.system(size: 10.5, weight: .semibold))
                                        .foregroundStyle(EgressTheme.secondaryText)
                                        .padding(.horizontal, 6.5)
                                        .padding(.vertical, 2)
                                        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                                }
                                if let via = egress?.viaProxy, hasProxyIP {
                                    Text(via ? "代理" : "直连")
                                        .font(.system(size: 10.5, weight: .semibold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 6.5)
                                        .padding(.vertical, 2)
                                        .background((via ? Color.orange : Color.green).opacity(0.9), in: Capsule())
                                }
                            } else if tsConnected {
                                Text("独立组网")
                                    .font(.system(size: 10.5, weight: .semibold))
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 6.5)
                                    .padding(.vertical, 2)
                                    .background(EgressTheme.teal.opacity(0.92), in: Capsule())
                                if appState.status.tunInterfaceActive && !appState.status.tunDevice.isEmpty {
                                    Text(appState.status.tunDevice)
                                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                                        .foregroundStyle(EgressTheme.secondaryText)
                                        .padding(.horizontal, 6.5)
                                        .padding(.vertical, 2)
                                        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                                }
                            }
                        }
                    }
                }

                Spacer(minLength: 0)

                // Bottom uptime + org
                HStack(spacing: 22) {
                    VStack(alignment: .leading, spacing: 1.5) {
                        Text("运行时长")
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(EgressTheme.tertiaryText)
                        TimelineView(.periodic(from: .now, by: 1.0)) { ctx in
                            Text(running ? EgressFormat.duration(from: appState.status.coreStartedAt, to: ctx.date) : "00:00:00")
                                .font(.system(size: 13, weight: .bold).monospacedDigit())
                                .foregroundStyle(EgressTheme.primaryText)
                        }
                    }
                    VStack(alignment: .leading, spacing: 1.5) {
                        Text("组织")
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(EgressTheme.tertiaryText)
                        Text(orgText)
                            .font(.system(size: 13, weight: .semibold))
                            .foregroundStyle(EgressTheme.primaryText)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)

            LiquidGlassPowerButton(isRunning: proxyRunning) {
                Task { await appState.toggleCoreRunning() }
            }
            .disabled(!appState.connected)
            .help(proxyRunning ? "关闭网络代理（不影响 Tailscale 组网）" : "开启网络代理")
            .padding(.trailing, 4)
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 14)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
        .bentoCard(cornerRadius: 14)
    }

    // MARK: - Row 2: Control Strip

    private var outboundModeCard: some View {
        HStack(spacing: 12) {
            Label("出站", systemImage: "arrow.triangle.branch")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(EgressTheme.secondaryText)
                .fixedSize()

            EgressSegmentedControl(
                title: "出站模式",
                selection: Binding(
                    get: { appState.status.settings.mode },
                    set: { newMode in Task { await appState.setMode(newMode) } }
                ),
                options: [
                    .init("规则", value: "rule", symbol: "list.bullet.rectangle"),
                    .init("全局", value: "global", symbol: "globe"),
                    .init("直连", value: "direct", symbol: "arrow.right.circle")
                ]
            )
            .controlSize(.regular)
            .disabled(!appState.connected)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .frame(maxHeight: .infinity)
        .bentoCard(cornerRadius: 18)
    }

    private func toggleCard(
        title: String,
        symbol: String,
        isOn: Bool,
        subtitle: String,
        accentIcon: Bool = false,
        onChange: @escaping (Bool) -> Void
    ) -> some View {
        HStack(spacing: 10) {
            Image(systemName: symbol)
                .font(.system(size: 14, weight: .semibold))
                .foregroundStyle(isOn || accentIcon ? Color.white : EgressTheme.secondaryText)
                .frame(width: 30, height: 30)
                .background(
                    (isOn || accentIcon ? EgressTheme.accent : EgressTheme.bentoInsetSurface),
                    in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                )
            VStack(alignment: .leading, spacing: 1) {
                Text(title)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                    .lineLimit(1)
                Text(subtitle)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(EgressTheme.tertiaryText)
                    .lineLimit(1)
            }
            Spacer(minLength: 4)
            Toggle(title, isOn: Binding(get: { isOn }, set: onChange))
                .toggleStyle(.egressSwitch(showsLabel: false))
                .disabled(!appState.connected)
        }
        .padding(.horizontal, 14)
        .frame(maxHeight: .infinity)
        .bentoCard(cornerRadius: 18)
    }

    // MARK: - Row 3: 4 Micro-Status Cards

    private var lanIPCard: some View {
        let lanIP = appState.status.lanIp.isEmpty ? "—" : appState.status.lanIp
        let gatewayOn = appState.status.proxyRunning && appState.status.settings.tunEnabled && appState.status.settings.gatewayMode
        let allowLan = appState.status.settings.allowLan || gatewayOn
        return VStack(alignment: .leading, spacing: 8) {
            HStack {
                Label("内网 IP", systemImage: "network")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                if appState.status.gatewayActive {
                    Text("网关")
                        .font(.system(size: 10, weight: .bold))
                        .foregroundStyle(Color.green)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 1.5)
                        .background(Color.green.opacity(0.14), in: Capsule())
                }
                Spacer()
                Button {
                    if !appState.status.lanIp.isEmpty {
                        copyText(appState.status.lanIp)
                        copiedLANIP = true
                        DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { copiedLANIP = false }
                    }
                } label: {
                    Image(systemName: copiedLANIP ? "checkmark" : "doc.on.doc")
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(copiedLANIP ? .green : EgressTheme.tertiaryText)
                }
                .buttonStyle(.plain)

                Button {
                    appState.selectedTab = .gateway
                    if appState.connected {
                        Task { await appState.refreshGatewayDevices() }
                    }
                } label: {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("前往网关与设备管理")
            }

            Text(lanIP)
                .font(.system(size: 19, weight: .bold, design: .rounded).monospacedDigit())
                .foregroundStyle(EgressTheme.primaryText)
                .lineLimit(1)
                .minimumScaleFactor(0.8)

            Spacer(minLength: 0)

            HStack(spacing: 8) {
                Image(systemName: gatewayOn ? "point.3.connected.trianglepath.dotted" : "wifi")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(allowLan ? EgressTheme.accent : EgressTheme.secondaryText)
                VStack(alignment: .leading, spacing: 0) {
                    Text(gatewayOn ? "局域网网关" : "局域网代理")
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                    Text(gatewayOn ? (appState.status.gatewayActive ? "网关 & DNS 就绪" : "网关已开启") : (allowLan ? "已开启" : "已关闭"))
                        .font(.system(size: 10, weight: .medium))
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
                Spacer(minLength: 2)
                Toggle(gatewayOn ? "局域网网关" : "局域网代理", isOn: Binding(
                    get: { gatewayOn ? true : allowLan },
                    set: { next in
                        Task {
                            if gatewayOn {
                                await appState.setGatewayMode(next)
                            } else {
                                await appState.setAllowLan(next)
                            }
                        }
                    }
                ))
                .toggleStyle(.egressSwitch(showsLabel: false))
                .scaleEffect(0.84)
                .disabled(!appState.connected)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
        }
        .padding(14)
        .bentoCard(cornerRadius: 18)
    }

    private var profileCard: some View {
        let activeList = appState.status.effectiveActiveProfiles
        let active = activeList.first
        let isHybrid = activeList.count >= 2
        return VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 6) {
                Label("配置", systemImage: "doc.text")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                Spacer()
                if let active, !isHybrid, !active.isLocalYAML {
                    Button {
                        Task { await appState.updateProfile(active) }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                    .buttonStyle(.plain)
                }
                Button {
                    appState.selectedTab = .profiles
                } label: {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
                .buttonStyle(.plain)
            }

            if isHybrid {
                HStack(spacing: 5) {
                    Text("混合节点池 · \(activeList.count) 个订阅")
                        .font(.system(size: 15, weight: .bold))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                    Spacer(minLength: 0)
                }
                Text(activeList.map(\.name).joined(separator: " + "))
                    .font(.system(size: 11))
                    .foregroundStyle(EgressTheme.tertiaryText)
                    .lineLimit(1)
                Spacer(minLength: 0)
                HStack {
                    Text("\(appState.status.activeTotalNodeCount) 个节点")
                        .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                        .foregroundStyle(EgressTheme.secondaryText)
                    Spacer()
                    Text("多订阅混用")
                        .font(.system(size: 10.5))
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
            } else if let active {
                Menu {
                    ForEach(appState.profiles) { prof in
                        Button {
                            if prof.id != active.id {
                                Task { await appState.activateProfile(prof) }
                            }
                        } label: {
                            if prof.id == active.id {
                                Label(prof.name, systemImage: "checkmark")
                            } else {
                                Text(prof.name)
                            }
                        }
                    }
                } label: {
                    HStack(spacing: 5) {
                        Text(active.name)
                            .font(.system(size: 15, weight: .bold))
                            .foregroundStyle(EgressTheme.primaryText)
                            .lineLimit(1)
                        if appState.profiles.count > 1 {
                            Image(systemName: "arrow.left.arrow.right")
                                .font(.system(size: 10, weight: .semibold))
                                .foregroundStyle(EgressTheme.tertiaryText)
                        }
                        Spacer(minLength: 0)
                    }
                }
                .menuStyle(.button)
                .buttonStyle(.plain)
                .menuIndicator(.hidden)
                .fixedSize(horizontal: false, vertical: true)

                HStack {
                    Text(EgressFormat.relativeUpdate(from: active.updatedAt))
                        .font(.system(size: 10.5))
                        .foregroundStyle(EgressTheme.tertiaryText)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    if let rem = EgressFormat.remainingDays(expire: active.expire) {
                        Text(rem)
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 0)

                if active.total > 0 {
                    let frac = min(1.0, max(0.0, Double(active.usedBytes) / Double(active.total)))
                    let pct = Int((frac * 100).rounded())
                    HStack(alignment: .firstTextBaseline) {
                        Text("\(pct)%")
                            .font(.system(size: 13.5, weight: .bold).monospacedDigit())
                            .foregroundStyle(EgressTheme.primaryText)
                        Text("已用")
                            .font(.system(size: 10.5))
                            .foregroundStyle(EgressTheme.tertiaryText)
                        Spacer(minLength: 2)
                        Text("\(ByteFormat.bytes(active.usedBytes)) / \(ByteFormat.bytes(active.total))")
                            .font(.system(size: 10, weight: .medium).monospacedDigit())
                            .foregroundStyle(EgressTheme.tertiaryText)
                            .lineLimit(1)
                    }
                    ProgressView(value: frac)
                        .progressViewStyle(.egressLinear(tint: frac > 0.85 ? .orange : EgressTheme.accent, height: 5))
                } else {
                    HStack {
                        Text("\(active.nodeCount) 个节点")
                            .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(EgressTheme.secondaryText)
                        Spacer()
                        Text(active.isLocalYAML ? "本地 YAML" : "不限流量")
                            .font(.system(size: 10.5))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                }
            } else {
                Spacer(minLength: 0)
                VStack(alignment: .leading, spacing: 8) {
                    Text("未导入配置")
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.secondaryText)
                    Button {
                        addProfile(.subscription)
                    } label: {
                        Label("导入订阅", systemImage: "plus")
                    }
                    .primaryGlassButton()
                    .controlSize(.small)
                }
                Spacer(minLength: 0)
            }
        }
        .padding(14)
        .bentoCard(cornerRadius: 18)
    }

    private var servicesCard: some View {
        let probes = appState.status.services?.services ?? []
        let displayTargets: [(id: String, name: String, glyph: String, color: Color)] = [
            ("google", "Google", "G", .blue),
            ("github", "GitHub", "chevron.left.forwardslash.chevron.right", EgressTheme.primaryText),
            ("youtube", "YouTube", "play.rectangle.fill", .red),
            ("openai", "OpenAI", "sparkles", .teal)
        ]
        let okCount = probes.filter(\.ok).count
        let pillLabel: String = {
            if appState.probingServices { return "检测中" }
            if probes.isEmpty { return "待检测" }
            if okCount == probes.count { return "全部可用" }
            if okCount == 0 { return "不可用" }
            return "\(okCount)/\(probes.count) 可用"
        }()
        let pillColor: Color = {
            if probes.isEmpty { return .secondary }
            if okCount == probes.count { return .green }
            if okCount == 0 { return .red }
            return .orange
        }()

        return VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 5) {
                Label("服务状态", systemImage: "checkmark.circle")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                    .lineLimit(1)
                Spacer(minLength: 2)
                Text(pillLabel)
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(.white)
                    .padding(.horizontal, 6.5)
                    .padding(.vertical, 2)
                    .background(pillColor.opacity(0.9), in: Capsule())
                    .lineLimit(1)
                Button {
                    Task { await appState.checkServices() }
                } label: {
                    if appState.probingServices {
                        ProgressView().controlSize(.mini)
                    } else {
                        Image(systemName: "bolt.fill")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                }
                .buttonStyle(.plain)
                .accessibilityLabel("检测服务连通性")
            }

            LazyVGrid(columns: [GridItem(.flexible(), spacing: 6), GridItem(.flexible(), spacing: 6)], spacing: 6) {
                ForEach(displayTargets, id: \.id) { target in
                    let probe = probes.first(where: { $0.id == target.id })
                    let delayText: String = {
                        guard let probe else { return "--" }
                        return probe.ok ? "\(probe.delayMs)ms" : "超时"
                    }()
                    let dotColor: Color = {
                        guard let probe else { return .secondary }
                        if !probe.ok { return .red }
                        if probe.delayMs < 250 { return .green }
                        if probe.delayMs < 600 { return .orange }
                        return .green
                    }()

                    HStack(spacing: 4) {
                        ZStack(alignment: .bottomTrailing) {
                            if target.id == "google" {
                                Text("G")
                                    .font(.system(size: 11.5, weight: .bold, design: .rounded))
                                    .foregroundStyle(EgressTheme.primaryText)
                                    .frame(width: 16, height: 16)
                            } else {
                                Image(systemName: target.glyph)
                                    .font(.system(size: 10.5, weight: .semibold))
                                    .foregroundStyle(EgressTheme.primaryText)
                                    .frame(width: 16, height: 16)
                            }
                            if probe != nil {
                                Circle()
                                    .fill(dotColor)
                                    .frame(width: 5, height: 5)
                                    .offset(x: 1, y: 1)
                            }
                        }
                        Text(delayText)
                            .font(.system(size: 10.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(probe == nil ? EgressTheme.tertiaryText : (probe!.ok ? EgressTheme.primaryText : EgressTheme.destructive))
                            .lineLimit(1)
                            .minimumScaleFactor(0.8)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 6)
                    .padding(.vertical, 7)
                    .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .help(target.name)
                }
            }
            Spacer(minLength: 0)
        }
        .padding(14)
        .bentoCard(cornerRadius: 18)
    }

    private var memoryCard: some View {
        let appMem = max(0, appState.appMemoryBytes)
        let coreMem = max(0, telemetry.memory)
        let totalMem = appMem + coreMem
        let parts = EgressFormat.bytesParts(totalMem)
        let appFrac = totalMem > 0 ? CGFloat(appMem) / CGFloat(totalMem) : 0.5
        let coreFrac = totalMem > 0 ? CGFloat(coreMem) / CGFloat(totalMem) : 0.0

        return VStack(alignment: .leading, spacing: 8) {
            HStack {
                Label("内存信息", systemImage: "memorychip")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                Spacer()
                Button {
                    appState.selectedTab = .settings
                } label: {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
                .buttonStyle(.plain)
            }

            HStack(alignment: .firstTextBaseline, spacing: 4) {
                Text(parts.value)
                    .font(.system(size: 22, weight: .bold, design: .rounded).monospacedDigit())
                    .foregroundStyle(EgressTheme.primaryText)
                    .contentTransition(.numericText())
                Text(parts.unit)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(EgressTheme.secondaryText)
            }

            Spacer(minLength: 0)

            GeometryReader { geo in
                HStack(spacing: 2) {
                    if totalMem > 0 {
                        Capsule()
                            .fill(EgressTheme.accent)
                            .frame(width: max(6, geo.size.width * appFrac))
                        if coreMem > 0 {
                            Capsule()
                                .fill(Color(.sRGB, red: 0.35, green: 0.72, blue: 0.99, opacity: 1))
                                .frame(width: max(6, geo.size.width * coreFrac - 2))
                        }
                    } else {
                        Capsule()
                            .fill(EgressTheme.bentoInsetSurface)
                    }
                }
            }
            .frame(height: 6)

            HStack(spacing: 4) {
                HStack(spacing: 3) {
                    Circle().fill(EgressTheme.accent).frame(width: 5, height: 5)
                    Text("应用 \(ByteFormat.bytes(appMem))")
                        .font(.system(size: 9.5, weight: .medium).monospacedDigit())
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(1)
                        .minimumScaleFactor(0.8)
                }
                Spacer(minLength: 2)
                HStack(spacing: 3) {
                    Circle().fill(Color(.sRGB, red: 0.35, green: 0.72, blue: 0.99, opacity: 1)).frame(width: 5, height: 5)
                    Text("内核 \(ByteFormat.bytes(coreMem))")
                        .font(.system(size: 9.5, weight: .medium).monospacedDigit())
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(1)
                        .minimumScaleFactor(0.8)
                }
            }
        }
        .padding(14)
        .bentoCard(cornerRadius: 18)
    }

    // MARK: - Row 4: Live Connections & Strategy Groups

    private var liveConnectionsCard: some View {
        let allConns = appState.connections.connections
        let tcpCount = allConns.filter { $0.metadata.network.caseInsensitiveCompare("tcp") == .orderedSame }.count
        let udpCount = allConns.filter { $0.metadata.network.caseInsensitiveCompare("udp") == .orderedSame }.count
        let visibleConns = Array(allConns.prefix(9))
        let now = Date()

        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Button {
                    appState.selectedTab = .connections
                } label: {
                    Text("\(appState.activeConnectionCount) 实时连接")
                        .font(.system(size: 12, weight: .semibold).monospacedDigit())
                        .foregroundStyle(.white)
                        .padding(.horizontal, 11)
                        .padding(.vertical, 5)
                        .background(EgressTheme.accent, in: Capsule())
                }
                .buttonStyle(.plain)

                Spacer()

                HStack(spacing: 6) {
                    Text("TCP \(tcpCount)")
                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                        .foregroundStyle(EgressTheme.secondaryText)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3.5)
                        .background(EgressTheme.bentoInsetSurface, in: Capsule())
                    Text("UDP \(udpCount)")
                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                        .foregroundStyle(EgressTheme.secondaryText)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3.5)
                        .background(EgressTheme.bentoInsetSurface, in: Capsule())
                }
            }

            // Column headers
            HStack(spacing: 5) {
                Text("来源").frame(width: 82, alignment: .leading)
                Text("目标").frame(maxWidth: .infinity, alignment: .leading)
                Text("协议").frame(width: 28, alignment: .center)
                Text("出口").frame(width: 68, alignment: .leading)
                Text("下载").frame(width: 48, alignment: .trailing)
                Text("上传").frame(width: 46, alignment: .trailing)
                Text("时长").frame(width: 24, alignment: .trailing)
            }
            .font(.system(size: 10.5, weight: .medium))
            .foregroundStyle(EgressTheme.tertiaryText)
            .padding(.horizontal, 6)
            .padding(.vertical, 5)
            .background(EgressTheme.bentoInsetSurface.opacity(0.75), in: RoundedRectangle(cornerRadius: 8, style: .continuous))

            if visibleConns.isEmpty {
                VStack(spacing: 6) {
                    Image(systemName: "arrow.left.arrow.right.circle")
                        .font(.system(size: 24))
                        .foregroundStyle(EgressTheme.tertiaryText)
                    Text("暂无活跃连接")
                        .font(.system(size: 13))
                        .foregroundStyle(EgressTheme.secondaryText)
                }
                .frame(maxWidth: .infinity, minHeight: 200)
            } else {
                VStack(spacing: 2) {
                    ForEach(visibleConns) { conn in
                        let proc = conn.metadata.displayProcess
                        let initial = String(proc.prefix(1)).uppercased()
                        let target = conn.metadata.destinationPort.isEmpty
                            ? conn.metadata.displayHost
                            : "\(conn.metadata.displayHost):\(conn.metadata.destinationPort)"
                        let outbound = conn.chains.first ?? "DIRECT"
                        let proto = conn.metadata.network.uppercased()

                        Button {
                            appState.selectedTab = .connections
                        } label: {
                            HStack(spacing: 5) {
                                HStack(spacing: 5) {
                                    Text(initial.isEmpty ? "•" : initial)
                                        .font(.system(size: 9.5, weight: .bold, design: .rounded))
                                        .foregroundStyle(EgressTheme.secondaryText)
                                        .frame(width: 16, height: 16)
                                        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 4.5, style: .continuous))
                                    Text(proc)
                                        .font(.system(size: 11, weight: .semibold))
                                        .foregroundStyle(EgressTheme.primaryText)
                                        .lineLimit(1)
                                }
                                .frame(width: 82, alignment: .leading)

                                Text(target)
                                    .font(.system(size: 11))
                                    .foregroundStyle(EgressTheme.secondaryText)
                                    .lineLimit(1)
                                    .truncationMode(.tail)
                                    .frame(maxWidth: .infinity, alignment: .leading)

                                Text(proto.isEmpty ? "-" : proto)
                                    .font(.system(size: 10, weight: .medium).monospacedDigit())
                                    .foregroundStyle(EgressTheme.tertiaryText)
                                    .frame(width: 28, alignment: .center)

                                Text(outbound)
                                    .font(.system(size: 10.5, weight: .medium))
                                    .foregroundStyle(outbound == "DIRECT" ? EgressTheme.secondaryText : EgressTheme.primaryText)
                                    .lineLimit(1)
                                    .frame(width: 68, alignment: .leading)

                                Text(ByteFormat.bytes(conn.download))
                                    .font(.system(size: 10.5).monospacedDigit())
                                    .foregroundStyle(EgressTheme.secondaryText)
                                    .lineLimit(1)
                                    .frame(width: 48, alignment: .trailing)

                                Text(ByteFormat.bytes(conn.upload))
                                    .font(.system(size: 10.5).monospacedDigit())
                                    .foregroundStyle(EgressTheme.tertiaryText)
                                    .lineLimit(1)
                                    .frame(width: 46, alignment: .trailing)

                                Text(EgressFormat.connectionAge(startISO: conn.start, now: now))
                                    .font(.system(size: 10).monospacedDigit())
                                    .foregroundStyle(EgressTheme.tertiaryText)
                                    .lineLimit(1)
                                    .frame(width: 24, alignment: .trailing)
                            }
                            .padding(.horizontal, 6)
                            .padding(.vertical, 5)
                            .egressHover(cornerRadius: 7)
                        }
                        .buttonStyle(.plain)
                    }
                }
            }
            Spacer(minLength: 0)
        }
        .padding(15)
        .frame(maxWidth: .infinity, minHeight: 308, alignment: .topLeading)
        .bentoCard(cornerRadius: 18)
    }

    private var strategyGroupsCard: some View {
        let selectors = appState.sortedProxyGroups.filter { $0.name != "GLOBAL" && $0.isGroup }
        let visibleGroups = Array(selectors.prefix(12))

        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                Label("策略组", systemImage: "point.3.connected.trianglepath.dotted")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                Text("\(selectors.count)")
                    .font(.system(size: 11, weight: .semibold).monospacedDigit())
                    .foregroundStyle(EgressTheme.secondaryText)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(EgressTheme.bentoInsetSurface, in: Capsule())
                Spacer()
                Button {
                    appState.selectedTab = .proxies
                } label: {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
                .buttonStyle(.plain)
            }

            if visibleGroups.isEmpty {
                VStack(spacing: 6) {
                    Image(systemName: "square.grid.2x2")
                        .font(.system(size: 24))
                        .foregroundStyle(EgressTheme.tertiaryText)
                    Text("暂无策略组")
                        .font(.system(size: 13))
                        .foregroundStyle(EgressTheme.secondaryText)
                }
                .frame(maxWidth: .infinity, minHeight: 200)
            } else {
                LazyVGrid(columns: [GridItem(.flexible(), spacing: 8), GridItem(.flexible(), spacing: 8)], spacing: 8) {
                    ForEach(visibleGroups) { group in
                        strategyGroupTile(group)
                    }
                }
            }
            Spacer(minLength: 0)
        }
        .padding(15)
        .frame(maxWidth: .infinity, minHeight: 308, alignment: .topLeading)
        .bentoCard(cornerRadius: 18)
    }

    @ViewBuilder
    private func strategyGroupTile(_ group: ProxyNode) -> some View {
        let nowName = group.now ?? "—"
        let delay = appState.groupDelays[nowName] ?? appState.proxies[nowName]?.latestDelay
        let dotColor: Color = {
            guard let delay else { return .secondary.opacity(0.6) }
            if delay <= 0 { return .red }
            if delay < 180 { return .green }
            if delay < 450 { return .orange }
            return .red
        }()
        let badgeChar = groupBadgeGlyph(for: group.name)

        let tileBody = HStack(spacing: 6) {
            Text(badgeChar)
                .font(.system(size: 11.5, weight: .bold, design: .rounded))
                .foregroundStyle(EgressTheme.secondaryText)
                .frame(width: 24, height: 24)
                .background(EgressTheme.bentoSurface, in: RoundedRectangle(cornerRadius: 6.5, style: .continuous))

            VStack(alignment: .leading, spacing: 1.5) {
                HStack(spacing: 3.5) {
                    Circle()
                        .fill(dotColor)
                        .frame(width: 5, height: 5)
                    Text(group.name)
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                        .minimumScaleFactor(0.86)
                }
                Text(nowName)
                    .font(.system(size: 10.5))
                    .foregroundStyle(EgressTheme.tertiaryText)
                    .lineLimit(1)
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 7)
        .padding(.vertical, 6.5)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
        .contentShape(RoundedRectangle(cornerRadius: 11, style: .continuous))

        if group.type == "Selector", let members = group.all, !members.isEmpty {
            Menu {
                ForEach(members.prefix(30), id: \.self) { candidate in
                    Button {
                        if candidate != group.now {
                            Task { await appState.selectProxy(group: group.name, node: candidate) }
                        }
                    } label: {
                        if candidate == group.now {
                            Label(candidate, systemImage: "checkmark")
                        } else {
                            Text(candidate)
                        }
                    }
                }
                Divider()
                Button("在节点页查看全部") {
                    appState.selectedTab = .proxies
                }
            } label: {
                tileBody
            }
            .menuStyle(.button)
            .buttonStyle(.plain)
            .menuIndicator(.hidden)
        } else {
            Button {
                appState.selectedTab = .proxies
            } label: {
                tileBody
            }
            .buttonStyle(.plain)
        }
    }

    private func groupBadgeGlyph(for name: String) -> String {
        let stripped = name.unicodeScalars.filter { scalar in
            let v = scalar.value
            return !(v >= 0x1F300 && v <= 0x1FAFF)
                && !(v >= 0x1F1E6 && v <= 0x1F1FF)
                && !(v >= 0x2600 && v <= 0x27BF)
                && !(v >= 0xFE00 && v <= 0xFE0F)
                && v != 0x200D
        }
        let clean = String(String.UnicodeScalarView(stripped)).trimmingCharacters(in: .whitespacesAndNewlines)
        if let first = clean.first {
            return String(first).uppercased()
        }
        return String(name.prefix(1)).uppercased()
    }

    private func copyText(_ text: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }
}

private struct TrafficSparklineCard: View {
    let title: String
    let symbol: String
    let tint: Color
    let rate: Int64
    let total: Int64
    let values: [Double]

    private var peak: Int64 {
        Int64(max(Double(rate), values.max() ?? 0))
    }

    private var series: [(idx: Int, val: Double)] {
        if values.count >= 2 {
            return values.enumerated().map { ($0.offset, $0.element) }
        }
        return [(0, 0), (1, Double(rate)), (2, 0)]
    }

    var body: some View {
        let parts = EgressFormat.rateParts(rate)
        let yMax = max(1024.0, (values.max() ?? 0) * 1.18, Double(rate) * 1.18)

        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 4) {
                    Image(systemName: symbol)
                        .font(.system(size: 11, weight: .bold))
                        .foregroundStyle(tint)
                    Text(title)
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(EgressTheme.secondaryText)
                    Spacer(minLength: 4)
                    Text("峰值 \(ByteFormat.rate(peak))")
                        .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                        .foregroundStyle(EgressTheme.tertiaryText)
                        .lineLimit(1)
                }

                HStack(alignment: .firstTextBaseline, spacing: 3) {
                    Text(parts.value)
                        .font(.system(size: 26, weight: .bold, design: .rounded).monospacedDigit())
                        .foregroundStyle(EgressTheme.primaryText)
                        .contentTransition(.numericText())
                    Text(parts.unit)
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.secondaryText)
                }

                Text("累计 \(ByteFormat.bytes(total))")
                    .font(.system(size: 11, weight: .medium).monospacedDigit())
                    .foregroundStyle(EgressTheme.tertiaryText)
            }
            .padding(.horizontal, 14)
            .padding(.top, 14)

            Spacer(minLength: 2)

            Chart(series, id: \.idx) { pt in
                AreaMark(
                    x: .value("t", pt.idx),
                    y: .value("v", pt.val)
                )
                .interpolationMethod(.catmullRom)
                .foregroundStyle(
                    LinearGradient(
                        colors: [tint.opacity(0.28), tint.opacity(0.03)],
                        startPoint: .top,
                        endPoint: .bottom
                    )
                )

                LineMark(
                    x: .value("t", pt.idx),
                    y: .value("v", pt.val)
                )
                .interpolationMethod(.catmullRom)
                .lineStyle(StrokeStyle(lineWidth: 1.75, lineCap: .round))
                .foregroundStyle(tint.opacity(0.85))
            }
            .chartXAxis(.hidden)
            .chartYAxis(.hidden)
            .chartLegend(.hidden)
            .chartYScale(domain: 0...yMax)
            .chartPlotStyle { plot in
                plot.background(.clear)
            }
            .frame(height: 58)
            .padding(.horizontal, -4)
            .padding(.bottom, -2)
            .allowsHitTesting(false)
        }
        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
        .bentoCard(cornerRadius: 14)
    }
}

private struct WeightedHStack: Layout {
    let weights: [CGFloat]
    var spacing: CGFloat = 14

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let totalWidth = proposal.width ?? 900
        let totalSpacing = spacing * CGFloat(max(0, subviews.count - 1))
        let usable = max(0, totalWidth - totalSpacing)
        let weightSum = max(0.001, weights.reduce(0, +))
        var maxH: CGFloat = 0
        for (i, sub) in subviews.enumerated() {
            let w = usable * ((i < weights.count ? weights[i] : 1) / weightSum)
            let sz = sub.sizeThatFits(ProposedViewSize(width: w, height: proposal.height))
            maxH = max(maxH, sz.height)
        }
        return CGSize(width: totalWidth, height: maxH)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let totalSpacing = spacing * CGFloat(max(0, subviews.count - 1))
        let usable = max(0, bounds.width - totalSpacing)
        let weightSum = max(0.001, weights.reduce(0, +))
        var x = bounds.minX
        for (i, sub) in subviews.enumerated() {
            let w = usable * ((i < weights.count ? weights[i] : 1) / weightSum)
            sub.place(
                at: CGPoint(x: x, y: bounds.minY),
                proposal: ProposedViewSize(width: w, height: bounds.height)
            )
            x += w + spacing
        }
    }
}
