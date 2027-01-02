import AppKit
import SwiftUI

struct MenuBarView: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.openWindow) private var openWindow
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback
    @Environment(\.egressIsOffscreenPreview) private var isOffscreenPreview

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            headerSection
            if !appState.connected {
                HStack(spacing: 6) {
                    Image(systemName: "wifi.exclamationmark")
                        .foregroundStyle(EgressTheme.destructive)
                    Text("后台服务已断开")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                    Spacer()
                    Button("重连") {
                        Task { await appState.reconnectDaemon() }
                    }
                    .secondaryGlassButton()
                    .controlSize(.mini)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(EgressTheme.destructive.opacity(0.14), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            }
            MenuBarTelemetryCard {
                openMainWindow(tab: .connections)
            }
            MenuBarEgressAndServicesCard()
            modePickerSection
            togglesSection
            if let selector = appState.primarySelectorGroup {
                quickSelectorSection(selector)
            }
            if let available = appState.updateState.available {
                Button {
                    openMainWindow(tab: .settings)
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "arrow.down.circle.fill")
                            .font(.system(size: 13, weight: .semibold))
                            .foregroundStyle(EgressTheme.accent)
                        Text("发现新版本 v\(available.versionName)")
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(EgressTheme.primaryText)
                        Spacer()
                        Text("查看")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(EgressTheme.accentText)
                        Image(systemName: "chevron.right")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(EgressTheme.accentText)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 7)
                    .background(EgressTheme.accentSoft, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                }
                .buttonStyle(.plain)
            }
            Rectangle()
                .fill(EgressTheme.divider)
                .frame(height: 1)
            footerButtons
        }
        .padding(14)
        .frame(width: 352)
        .background(EgressTheme.canvas)
        .onAppear { appState.setMenuBarVisible(true) }
        .onDisappear { appState.setMenuBarVisible(false) }
        .onReceive(NotificationCenter.default.publisher(for: AppDockPolicy.openMainWindowNotification)) { _ in
            openWindow(id: "main")
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    private func openMainWindow(tab: SidebarTab? = nil) {
        AppDockPolicy.apply(AppDockPolicy.showInDock)
        if let tab {
            appState.selectedTab = tab
        }
        openWindow(id: "main")
        NSApp.activate(ignoringOtherApps: true)
    }

    private var headerSection: some View {
        HStack(spacing: 8) {
            AppBrandIcon(size: 28)
            VStack(alignment: .leading, spacing: 1) {
                Text("Egresscope")
                    .font(.system(size: 15.5, weight: .bold, design: .rounded))
                    .foregroundStyle(EgressTheme.primaryText)
                if appState.status.hasActiveProfile {
                    Text(appState.status.activeProfileSummaryTitle)
                        .font(.caption2)
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(1)
                } else {
                    Text("未选择配置")
                        .font(.caption2)
                        .foregroundStyle(EgressTheme.secondaryText)
                }
            }
            Spacer(minLength: 4)
            HStack(spacing: 5) {
                if appState.status.gatewayActive {
                    StatusPill(label: "网关", symbol: "wifi.router", tone: .green)
                }
                StatusPill(
                    label: appState.status.privileged ? "Service" : "User",
                    symbol: appState.status.privileged ? "lock.open.fill" : "person.fill",
                    tone: appState.status.privileged ? .green : .orange
                )
            }
        }
    }

    private var modePickerSection: some View {
        EgressSegmentedControl(
            title: "出站模式",
            selection: Binding(
                get: { appState.status.settings.mode },
                set: { newMode in Task { await appState.setMode(newMode) } }
            ),
            options: [
                EgressPickerOption("规则", value: "rule"),
                EgressPickerOption("全局", value: "global"),
                EgressPickerOption("直连", value: "direct"),
            ]
        )
    }

    private var togglesSection: some View {
        let proxyOn = appState.status.proxyRunning
        let ts = appState.status.tailscale
        let tsEnabled = appState.status.settings.tailscale.enabled
        let tsSubtitle: String = {
            if !tsEnabled { return "已关闭" }
            if ts.state == "connected" {
                let ip = ts.selfPeer?.primaryIPv4 ?? ts.tailscaleIp
                let prefix = proxyOn ? "已连接" : "独立组网"
                return ip.isEmpty ? prefix : "\(prefix) · \(ip)"
            }
            if ts.state == "needs_login" { return "待浏览器登录" }
            return "连接中..."
        }()
        return VStack(spacing: 7) {
            HStack {
                VStack(alignment: .leading, spacing: 1) {
                    Text("系统代理")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(EgressTheme.primaryText)
                    Text(proxyOn && appState.status.settings.systemProxy ? "127.0.0.1:\(String(appState.status.settings.mixedPort))" : "已关闭")
                        .font(.caption2.monospaced())
                        .foregroundStyle(EgressTheme.secondaryText)
                }
                Spacer()
                Toggle("系统代理", isOn: Binding(
                    get: { proxyOn && appState.status.settings.systemProxy },
                    set: { enabled in Task { await appState.setSystemProxy(enabled) } }
                ))
                .toggleStyle(.egressSwitch(showsLabel: false))
            }

            Rectangle()
                .fill(EgressTheme.divider)
                .frame(height: 1)

            HStack {
                VStack(alignment: .leading, spacing: 1) {
                    HStack(spacing: 4) {
                        Text("TUN 虚拟网卡")
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(EgressTheme.primaryText)
                        if !appState.status.privileged {
                            Image(systemName: "lock.fill")
                                .font(.caption2)
                                .foregroundStyle(.orange)
                        }
                    }
                    Text(
                        appState.status.tunScope == "tailscale" && appState.status.tunInterfaceActive
                            ? "独立组网运行中（未接管公网）"
                            : (appState.status.privileged ? appState.status.settings.tunStack : "未授权")
                    )
                    .font(.caption2)
                    .foregroundStyle(EgressTheme.secondaryText)
                }
                Spacer()
                Toggle("TUN 虚拟网卡", isOn: Binding(
                    get: { proxyOn && appState.status.settings.tunEnabled },
                    set: { enabled in Task { await appState.setTUNEnabled(enabled) } }
                ))
                .toggleStyle(.egressSwitch(showsLabel: false))
            }

            Rectangle()
                .fill(EgressTheme.divider)
                .frame(height: 1)

            HStack {
                VStack(alignment: .leading, spacing: 1) {
                    Text("Tailscale 组网")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(EgressTheme.primaryText)
                    Text(tsSubtitle)
                        .font(.caption2.monospaced())
                        .foregroundStyle(tsEnabled && ts.state == "connected" ? EgressTheme.teal : EgressTheme.secondaryText)
                }
                Spacer()
                Toggle("Tailscale 组网", isOn: Binding(
                    get: { tsEnabled },
                    set: { enabled in Task { await appState.setTailscaleEnabled(enabled) } }
                ))
                .toggleStyle(.egressSwitch(showsLabel: false))
            }
        }
        .padding(10)
        .glassPanel(cornerRadius: 14)
    }

    private func quickSelectorSection(_ group: ProxyNode) -> some View {
        let delay = appState.activeSelectedNodeDelay
        return VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Text(group.name)
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(EgressTheme.secondaryText)
                Spacer(minLength: 4)
                if let now = group.now {
                    Text(now)
                        .font(.caption.weight(.medium))
                        .lineLimit(1)
                        .foregroundStyle(EgressTheme.primaryText)
                }
                if let delay, appState.status.proxyRunning {
                    Text(delay > 0 ? "\(delay)ms" : "超时")
                        .font(.system(size: 10.5, weight: .semibold).monospacedDigit())
                        .foregroundStyle(delay <= 0 ? EgressTheme.destructive : (delay < 250 ? .green : .orange))
                }
            }
            if let nodes = group.all, !nodes.isEmpty {
                EgressMenuPicker(
                    title: group.name,
                    selection: Binding(
                        get: { group.now ?? nodes.first ?? "" },
                        set: { target in
                            Task { await appState.selectProxy(group: group.name, node: target) }
                        }
                    ),
                    options: nodes.map { EgressPickerOption($0, value: $0) }
                )
            }
        }
        .padding(10)
        .glassPanel(cornerRadius: 14)
    }

    private var footerButtons: some View {
        GlassCluster(spacing: 8) {
            Button {
                openMainWindow()
            } label: {
                Label("主界面", systemImage: "macwindow")
            }
            .primaryGlassButton()

            Spacer()

            Button {
                Task { await appState.toggleCoreRunning() }
            } label: {
                Text(appState.status.proxyRunning ? "停止代理" : "启动代理")
            }
            .secondaryGlassButton()

            Button {
                openMainWindow(tab: .settings)
                Task { await appState.checkForUpdates(silent: false) }
            } label: {
                Image(systemName: "arrow.down.circle")
            }
            .secondaryGlassButton()
            .help("检查更新")

            Button {
                NSApplication.shared.terminate(nil)
            } label: {
                Image(systemName: "power")
            }
            .secondaryGlassButton()
            .help("退出 Egresscope")
        }
        .controlSize(.small)
    }
}

private struct MenuBarTelemetryCard: View {
    @EnvironmentObject private var appState: AppState
    @EnvironmentObject private var telemetry: TelemetryStore
    @Environment(\.egressIsOffscreenPreview) private var isOffscreenPreview
    let onOpenConnections: () -> Void

    private var downValues: [Double] {
        let hist = telemetry.trafficHistory
        if hist.count >= 2 {
            return hist.suffix(30).map { Double($0.down) }
        }
        return [0, Double(telemetry.traffic.down), 0]
    }

    private var upValues: [Double] {
        let hist = telemetry.trafficHistory
        if hist.count >= 2 {
            return hist.suffix(30).map { Double($0.up) }
        }
        return [0, Double(telemetry.traffic.up), 0]
    }

    private var yMax: Double {
        let maxDown = downValues.max() ?? 0
        let maxUp = upValues.max() ?? 0
        return max(1024.0, max(maxDown, maxUp) * 1.18, Double(max(telemetry.traffic.down, telemetry.traffic.up)) * 1.18)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .top, spacing: 8) {
                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 4) {
                        Image(systemName: "arrow.down")
                            .font(.system(size: 10.5, weight: .bold))
                            .foregroundStyle(EgressTheme.accentText)
                        Text(ByteFormat.rate(telemetry.traffic.down))
                            .font(.system(size: 13.5, weight: .bold, design: .rounded).monospacedDigit())
                            .foregroundStyle(EgressTheme.primaryText)
                            .contentTransition(.numericText())
                    }
                    Text("累计 \(ByteFormat.bytes(telemetry.downloadTotal))")
                        .font(.system(size: 10, weight: .medium).monospacedDigit())
                        .foregroundStyle(EgressTheme.tertiaryText)
                }

                Spacer(minLength: 4)

                VStack(alignment: .trailing, spacing: 2) {
                    HStack(spacing: 4) {
                        Text(ByteFormat.rate(telemetry.traffic.up))
                            .font(.system(size: 13.5, weight: .bold, design: .rounded).monospacedDigit())
                            .foregroundStyle(EgressTheme.primaryText)
                            .contentTransition(.numericText())
                        Image(systemName: "arrow.up")
                            .font(.system(size: 10.5, weight: .bold))
                            .foregroundStyle(EgressTheme.teal)
                    }
                    Text("累计 \(ByteFormat.bytes(telemetry.uploadTotal))")
                        .font(.system(size: 10, weight: .medium).monospacedDigit())
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
            }

            MenuBarMiniSparkline(
                downValues: downValues,
                upValues: upValues,
                yMax: yMax
            )
            .frame(height: 36)
            .allowsHitTesting(false)

            HStack(spacing: 8) {
                Button(action: onOpenConnections) {
                    HStack(spacing: 4) {
                        Image(systemName: "point.3.connected.trianglepath.dotted")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(EgressTheme.accentText)
                        Text("\(appState.activeConnectionCount) 活跃连接")
                            .font(.system(size: 10.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(EgressTheme.secondaryText)
                        Image(systemName: "chevron.right")
                            .font(.system(size: 8.5, weight: .bold))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                }
                .buttonStyle(.plain)

                Spacer(minLength: 4)

                if appState.isMenuBarOpen || isOffscreenPreview {
                    TimelineView(.periodic(from: .now, by: 1.0)) { ctx in
                        uptimeLabel(now: ctx.date)
                    }
                } else {
                    uptimeLabel(now: Date())
                }
            }
        }
        .padding(10)
        .glassPanel(cornerRadius: 14)
    }

    private func uptimeLabel(now: Date) -> some View {
        HStack(spacing: 3.5) {
            Circle()
                .fill(appState.status.running ? Color.green : EgressTheme.tertiaryText)
                .frame(width: 5, height: 5)
            Text(appState.status.running ? EgressFormat.duration(from: appState.status.coreStartedAt, to: now) : "已停止")
                .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                .foregroundStyle(EgressTheme.tertiaryText)
        }
    }
}

private struct MenuBarMiniSparkline: View {
    let downValues: [Double]
    let upValues: [Double]
    let yMax: Double

    var body: some View {
        Canvas { context, size in
            guard size.width > 1, size.height > 1 else { return }
            let safeMax = max(1.0, yMax)
            let topPad: CGFloat = 2
            let bottomPad: CGFloat = 2
            let usableHeight = max(1, size.height - topPad - bottomPad)

            func mapPoints(_ values: [Double]) -> [CGPoint] {
                guard !values.isEmpty else { return [] }
                if values.count == 1 {
                    let y = topPad + usableHeight * (1 - CGFloat(min(1, max(0, values[0] / safeMax))))
                    return [CGPoint(x: 0, y: y), CGPoint(x: size.width, y: y)]
                }
                let step = size.width / CGFloat(values.count - 1)
                return values.enumerated().map { idx, val in
                    let clamped = min(1.0, max(0.0, val / safeMax))
                    return CGPoint(
                        x: CGFloat(idx) * step,
                        y: topPad + usableHeight * CGFloat(1.0 - clamped)
                    )
                }
            }

            func smoothPath(_ pts: [CGPoint]) -> Path {
                var path = Path()
                guard let first = pts.first else { return path }
                path.move(to: first)
                if pts.count == 2 {
                    path.addLine(to: pts[1])
                    return path
                }
                for i in 1..<pts.count {
                    let prev = pts[i - 1]
                    let curr = pts[i]
                    let mid = CGPoint(x: (prev.x + curr.x) * 0.5, y: (prev.y + curr.y) * 0.5)
                    if i == 1 {
                        path.addLine(to: mid)
                    } else {
                        path.addQuadCurve(to: mid, control: prev)
                    }
                }
                if let last = pts.last {
                    path.addLine(to: last)
                }
                return path
            }

            let downPts = mapPoints(downValues)
            if let first = downPts.first, let last = downPts.last {
                let linePath = smoothPath(downPts)
                var areaPath = linePath
                areaPath.addLine(to: CGPoint(x: last.x, y: size.height - bottomPad))
                areaPath.addLine(to: CGPoint(x: first.x, y: size.height - bottomPad))
                areaPath.closeSubpath()

                context.fill(
                    areaPath,
                    with: .linearGradient(
                        Gradient(colors: [EgressTheme.accent.opacity(0.24), EgressTheme.accent.opacity(0.02)]),
                        startPoint: CGPoint(x: 0, y: topPad),
                        endPoint: CGPoint(x: 0, y: size.height - bottomPad)
                    )
                )
                context.stroke(
                    linePath,
                    with: .color(EgressTheme.accent.opacity(0.9)),
                    style: StrokeStyle(lineWidth: 1.5, lineCap: .round, lineJoin: .round)
                )
            }

            let upPts = mapPoints(upValues)
            if !upPts.isEmpty {
                let upPath = smoothPath(upPts)
                context.stroke(
                    upPath,
                    with: .color(EgressTheme.teal.opacity(0.85)),
                    style: StrokeStyle(lineWidth: 1.25, lineCap: .round, lineJoin: .round)
                )
            }
        }
    }
}

private struct MenuBarEgressAndServicesCard: View {
    @EnvironmentObject private var appState: AppState
    @State private var copiedIP = false

    private static let serviceTargets: [(id: String, name: String, glyph: String, isTextGlyph: Bool)] = [
        ("google", "Google", "G", true),
        ("github", "GitHub", "chevron.left.forwardslash.chevron.right", false),
        ("youtube", "YouTube", "play.rectangle.fill", false),
        ("openai", "OpenAI", "sparkles", false),
    ]

    var body: some View {
        let running = appState.status.running
        let proxyRunning = appState.status.proxyRunning
        let ts = appState.status.tailscale
        let tsEnabled = appState.status.settings.tailscale.enabled
        let tsConnected = tsEnabled && ts.state == "connected"
        let tsStandalone = !proxyRunning && running && tsEnabled
        let egress = appState.status.egress
        let hasProxyIP = proxyRunning && !(egress?.ip.isEmpty ?? true)
        let tsIP = ts.selfPeer?.primaryIPv4 ?? ts.tailscaleIp
        let copyableIP = hasProxyIP ? (egress?.ip ?? "") : (tsConnected ? tsIP : "")

        let flag: String = {
            if hasProxyIP {
                return EgressFormat.flagEmoji(for: egress?.countryCode ?? "")
            }
            if tsStandalone { return "🔗" }
            return "🌐"
        }()

        let headline: String = {
            if copiedIP { return "已复制 IP" }
            if proxyRunning {
                return hasProxyIP ? (egress?.ip ?? "") : "出口探测中..."
            }
            if tsConnected {
                return tsIP.isEmpty ? "Tailscale 已连接" : tsIP
            }
            if tsStandalone {
                return ts.state == "needs_login" ? "Tailscale 待登录" : "Tailscale 连接中..."
            }
            return "未连接"
        }()

        let subtitle: String = {
            if proxyRunning {
                var parts: [String] = []
                if let country = egress?.country, !country.isEmpty {
                    parts.append(country)
                }
                if let org = egress?.org, !org.isEmpty {
                    parts.append(org)
                } else if let isp = egress?.ispType, !isp.isEmpty {
                    parts.append(isp)
                }
                if !parts.isEmpty {
                    return parts.joined(separator: " · ")
                }
                return appState.activeSelectedNodeName ?? "等待出口信息"
            }
            if tsConnected { return "独立组网 · 公网直连" }
            if tsStandalone { return "仅运行 Tailscale 组网" }
            return "代理已停止"
        }()

        let probes = appState.status.services?.services ?? []

        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                Text(flag)
                    .font(.system(size: 16))
                    .frame(width: 28, height: 28)
                    .background(EgressTheme.bentoInsetSurface, in: Circle())

                VStack(alignment: .leading, spacing: 1.5) {
                    Button {
                        guard !copyableIP.isEmpty else { return }
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(copyableIP, forType: .string)
                        copiedIP = true
                        DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                            copiedIP = false
                        }
                    } label: {
                        HStack(spacing: 4) {
                            Text(headline)
                                .font(.system(size: 13, weight: .bold, design: .rounded).monospacedDigit())
                                .foregroundStyle(copiedIP ? .green : EgressTheme.primaryText)
                                .lineLimit(1)
                            if let via = egress?.viaProxy, hasProxyIP, !copiedIP {
                                Text(via ? "代理" : "直连")
                                    .font(.system(size: 9.5, weight: .semibold))
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 5)
                                    .padding(.vertical, 1)
                                    .background((via ? Color.orange : Color.green).opacity(0.9), in: Capsule())
                            }
                        }
                    }
                    .buttonStyle(.plain)
                    .help(copyableIP.isEmpty ? "当前无出口 IP" : "点击复制 \(copyableIP)")

                    Text(subtitle)
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }

                Spacer(minLength: 4)

                HStack(spacing: 6) {
                    if proxyRunning {
                        Button {
                            Task { await appState.refreshEgress() }
                        } label: {
                            Group {
                                if appState.refreshingEgress {
                                    ProgressView().controlSize(.mini)
                                } else {
                                    Image(systemName: "arrow.clockwise")
                                        .font(.system(size: 11, weight: .semibold))
                                        .foregroundStyle(EgressTheme.secondaryText)
                                }
                            }
                            .frame(width: 22, height: 22)
                            .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .help("刷新出口 IP")
                    }

                    Button {
                        Task { await appState.checkServices() }
                    } label: {
                        Group {
                            if appState.probingServices {
                                ProgressView().controlSize(.mini)
                            } else {
                                Image(systemName: "bolt.fill")
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(EgressTheme.accentText)
                            }
                        }
                        .frame(width: 22, height: 22)
                        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .disabled(!appState.connected || appState.probingServices)
                    .help("检测服务连通性")
                }
            }

            Rectangle()
                .fill(EgressTheme.divider)
                .frame(height: 1)

            HStack(spacing: 6) {
                ForEach(Self.serviceTargets, id: \.id) { target in
                    let probe = probes.first(where: { $0.id == target.id })
                    let delayText: String = {
                        guard let probe else { return "--" }
                        return probe.ok ? "\(probe.delayMs)ms" : "超时"
                    }()
                    let dotColor: Color = {
                        guard let probe else { return EgressTheme.tertiaryText }
                        if !probe.ok { return EgressTheme.destructive }
                        if probe.delayMs < 250 { return .green }
                        if probe.delayMs < 600 { return .orange }
                        return .green
                    }()

                    Button {
                        guard appState.connected && !appState.probingServices else { return }
                        Task { await appState.checkServices() }
                    } label: {
                        HStack(spacing: 3.5) {
                            Circle()
                                .fill(dotColor)
                                .frame(width: 5, height: 5)
                            if target.isTextGlyph {
                                Text(target.glyph)
                                    .font(.system(size: 10, weight: .bold, design: .rounded))
                                    .foregroundStyle(EgressTheme.secondaryText)
                            } else {
                                Image(systemName: target.glyph)
                                    .font(.system(size: 9.5, weight: .semibold))
                                    .foregroundStyle(EgressTheme.secondaryText)
                            }
                            Text(delayText)
                                .font(.system(size: 10, weight: .semibold).monospacedDigit())
                                .foregroundStyle(probe == nil ? EgressTheme.tertiaryText : (probe!.ok ? EgressTheme.primaryText : EgressTheme.destructive))
                                .lineLimit(1)
                                .minimumScaleFactor(0.8)
                        }
                        .frame(maxWidth: .infinity)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 5.5)
                        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .help("\(target.name)：\(delayText)")
                }
            }
        }
        .padding(10)
        .glassPanel(cornerRadius: 14)
    }
}
