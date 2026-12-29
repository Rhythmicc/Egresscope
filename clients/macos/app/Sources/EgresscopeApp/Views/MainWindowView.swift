import SwiftUI

struct MainWindowView: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.egressIsOffscreenPreview) private var isOffscreenPreview
    @State private var importSource: ProfileSource?

    var body: some View {
        HStack(spacing: 0) {
            sidebar
                .frame(width: 224)
                .background(EgressTheme.sidebarCanvas.ignoresSafeArea())

            Rectangle()
                .fill(EgressTheme.border)
                .frame(width: 1)
                .ignoresSafeArea()

            detailPane
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(WindowCanvasBackdrop())
        }
        .ignoresSafeArea(.container, edges: .top)
        .sheet(item: $importSource) { source in
            ProfileImportSheet(initialSource: source)
                .environmentObject(appState)
                .environmentObject(appState.telemetry)
        }
        .alert("开启 TUN 虚拟网卡", isPresented: $appState.showServiceInstallPrompt) {
            Button("取消", role: .cancel) {}
            Button("授权安装并开启") {
                Task { await appState.installServiceMode(enableTUNAfterward: true) }
            }
        } message: {
            Text("TUN 需要一次管理员授权安装系统后台服务（com.egresscope.daemon）。安装后日常切换 TUN 无需再次输入密码。")
        }
    }

    private var detailPane: some View {
        VStack(spacing: 0) {
            detailHeaderBar

            Rectangle()
                .fill(EgressTheme.divider)
                .frame(height: 1)

            VStack(spacing: 0) {
                if !appState.connected {
                    statusBanner(
                        tone: .red,
                        symbol: "wifi.exclamationmark",
                        message: "后台服务已断开"
                    ) {
                        Button("重新连接") {
                            Task { await appState.reconnectDaemon() }
                        }
                        .secondaryGlassButton()
                        .controlSize(.small)
                    }
                    .padding(.horizontal, EgressTheme.inset)
                    .padding(.top, 12)
                }

                if let error = appState.errorBanner, !error.isEmpty {
                    statusBanner(
                        tone: .orange,
                        symbol: "exclamationmark.triangle.fill",
                        message: error
                    ) {
                        Button {
                            appState.errorBanner = nil
                        } label: {
                            Image(systemName: "xmark")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(EgressTheme.primaryText)
                                .padding(4)
                                .contentShape(Rectangle())
                                .accessibilityLabel("关闭错误提示")
                        }
                        .buttonStyle(.plain)
                    }
                    .padding(.horizontal, EgressTheme.inset)
                    .padding(.top, 12)
                }

                detailContent
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .padding(.top, 8)
            }
            .overlay(alignment: .bottomTrailing) {
                if let toast = appState.activeToast {
                    HStack(spacing: 9) {
                        Image(systemName: "checkmark.circle.fill")
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(EgressTheme.teal)
                        Text(toast.message)
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(EgressTheme.primaryText)
                            .lineLimit(2)
                        if let actionLabel = toast.actionLabel, let action = toast.action {
                            Button(actionLabel) {
                                action()
                                appState.dismissToast()
                            }
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(EgressTheme.accentText)
                            .buttonStyle(.plain)
                            .padding(.horizontal, 8)
                            .padding(.vertical, 3)
                            .background(EgressTheme.accent.opacity(0.14), in: Capsule())
                        }
                        Button {
                            appState.dismissToast()
                        } label: {
                            Image(systemName: "xmark")
                                .font(.system(size: 10, weight: .semibold))
                                .foregroundStyle(EgressTheme.secondaryText)
                                .padding(3)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("关闭提示")
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 9)
                    .background(EgressTheme.bentoSurface, in: Capsule())
                    .overlay { Capsule().strokeBorder(EgressTheme.controlBorder, lineWidth: 1) }
                    .shadow(color: Color.black.opacity(0.18), radius: 8, x: 0, y: 3)
                    .padding(18)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                }
            }
            .animation(.easeOut(duration: 0.18), value: appState.activeToast?.id)
        }
    }

    private var detailHeaderBar: some View {
        HStack(alignment: .center, spacing: 12) {
            Text(appState.selectedTab.title)
                .font(.system(size: 19, weight: .semibold))
                .tracking(-0.3)
                .foregroundStyle(EgressTheme.primaryText)
                .accessibilityAddTraits(.isHeader)

            Spacer(minLength: 8)

            HStack(spacing: 10) {
                if let message = appState.busyMessage {
                    busyStatusPill(message)
                }
                if appState.selectedTab == .proxies || appState.selectedTab == .gateway {
                    modePickerPill
                }
                toolbarAddProfileButton
            }
        }
        .padding(.horizontal, EgressTheme.inset)
        .frame(height: 54)
        .background {
            WindowDragHandle()
        }
    }

    private func statusBanner<Trailing: View>(
        tone: Color,
        symbol: String,
        message: String,
        @ViewBuilder trailing: () -> Trailing
    ) -> some View {
        HStack(alignment: .center, spacing: 10) {
            Image(systemName: symbol)
                .foregroundStyle(tone)
                .accessibilityHidden(true)
            Text(message)
                .font(.subheadline)
                .foregroundStyle(EgressTheme.primaryText)
                .lineLimit(2)
                .textSelection(.enabled)
            Spacer(minLength: 8)
            trailing()
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(tone.opacity(0.12), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(tone.opacity(0.26), lineWidth: 1)
        }
    }

    private var sidebar: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 10) {
                AppBrandIcon(size: 32)
                HStack(spacing: 6) {
                    Text("Egresscope")
                        .font(.system(size: 16.5, weight: .bold))
                        .tracking(-0.2)
                        .foregroundStyle(EgressTheme.primaryText)
                    if appState.status.privileged {
                        Image(systemName: "lock.open.fill")
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(.green)
                    }
                }
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 14)
            .padding(.top, isOffscreenPreview ? 16 : 38)
            .padding(.bottom, 6)
            .background {
                WindowDragHandle()
            }

            ScrollView(.vertical, showsIndicators: false) {
                VStack(spacing: 3) {
                    ForEach(Array(SidebarTab.allCases.enumerated()), id: \.element.id) { index, tab in
                        SidebarNavRow(
                            tab: tab,
                            active: appState.selectedTab == tab,
                            badge: sidebarBadge(for: tab),
                            shortcutDigit: index < 9 ? Character("\(index + 1)") : nil
                        ) {
                            withAnimation(.easeOut(duration: 0.14)) {
                                appState.selectedTab = tab
                            }
                            if tab == .rules && appState.connected {
                                Task { await appState.refreshRules() }
                            } else if tab == .gateway && appState.connected {
                                Task { await appState.refreshGatewayDevices() }
                            }
                        }
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 2)
            }
            .frame(maxHeight: .infinity)

            SidebarTrafficDock()
                .padding(.horizontal, 10)
                .padding(.bottom, 12)
        }
    }

    private func busyStatusPill(_ message: String) -> some View {
        HStack(spacing: 7) {
            ProgressView().controlSize(.small)
            Text(message)
                .font(.system(size: 12.5, weight: .medium))
                .foregroundStyle(EgressTheme.primaryText)
                .lineLimit(1)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 6)
        .glassControl(interactive: false)
    }

    private func sidebarBadge(for tab: SidebarTab) -> String? {
        switch tab {
        case .profiles:
            return appState.profiles.isEmpty ? nil : "\(appState.profiles.count)"
        case .rules:
            let count = appState.status.rulesSummary.customCount
            return count > 0 ? "\(count)" : nil
        case .mesh:
            let ts = appState.status.tailscale
            if ts.state == "needs_login" { return "登录" }
            if ts.state == "needs_approval" { return "审批" }
            if ts.enabled && ts.state == "connected" {
                return ts.onlineCount > 0 ? "\(ts.onlineCount)" : "ON"
            }
            return nil
        case .gateway:
            if appState.status.gatewayActive {
                let count = appState.gatewayDevices.onlineCount
                return count > 0 ? "\(count)" : "ON"
            }
            if appState.status.proxyRunning && appState.status.settings.allowLan {
                return "LAN"
            }
            return nil
        case .connections:
            let count = appState.activeConnectionCount
            return count > 0 ? "\(count)" : nil
        case .settings:
            return appState.updateState.available != nil ? "新" : nil
        default:
            return nil
        }
    }

    private var modePickerPill: some View {
        EgressSegmentedControl(
            title: "出站模式",
            selection: Binding(
                get: { appState.status.settings.mode },
                set: { newMode in Task { await appState.setMode(newMode) } }
            ),
            options: [
                .init("规则", value: "rule"),
                .init("全局", value: "global"),
                .init("直连", value: "direct")
            ]
        )
        .controlSize(.regular)
        .frame(width: 204)
        .disabled(!appState.connected)
    }

    private var toolbarAddProfileButton: some View {
        Button {
            importSource = .subscription
        } label: {
            Label("添加配置", systemImage: "plus")
                .labelStyle(.titleAndIcon)
        }
        .primaryGlassButton()
        .controlSize(.regular)
        .fixedSize()
        .keyboardShortcut("n", modifiers: .command)
    }

    @ViewBuilder private var detailContent: some View {
        switch appState.selectedTab {
        case .overview: OverviewView(addProfile: { importSource = $0 })
        case .proxies: ProxiesView(addProfile: { importSource = $0 })
        case .profiles: ProfilesView(addProfile: { importSource = $0 })
        case .rules: RulesView()
        case .mesh: TailscaleView()
        case .gateway: GatewayView()
        case .connections: ConnectionsView()
        case .logs: LogsView()
        case .settings: SettingsView()
        }
    }
}

private struct SidebarNavRow: View {
    @State private var hovered = false

    let tab: SidebarTab
    let active: Bool
    let badge: String?
    let shortcutDigit: Character?
    let action: () -> Void

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 9, style: .continuous)

        let button = Button(action: action) {
            HStack(spacing: 10) {
                Image(systemName: tab.systemImage)
                    .font(.system(size: 14.5, weight: active ? .semibold : .medium))
                    .foregroundStyle(
                        active
                            ? Color.white
                            : (hovered ? EgressTheme.primaryText : EgressTheme.secondaryText)
                    )
                    .frame(width: 20, alignment: .center)
                    .accessibilityHidden(true)

                Text(tab.title)
                    .font(.system(size: 14, weight: active ? .semibold : .medium))
                    .foregroundStyle(active ? Color.white : (hovered ? EgressTheme.primaryText : EgressTheme.secondaryText))
                    .lineLimit(1)

                Spacer(minLength: 6)

                if let badge {
                    Text(badge)
                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                        .foregroundStyle(active ? Color.white : EgressTheme.secondaryText)
                        .padding(.horizontal, 6.5)
                        .padding(.vertical, 2)
                        .background(
                            active ? Color.white.opacity(0.20) : EgressTheme.bentoInsetSurface,
                            in: Capsule()
                        )
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background {
                if active {
                    shape.fill(EgressTheme.accent)
                } else if hovered {
                    shape.fill(EgressTheme.hoverSurface)
                }
            }
            .contentShape(shape)
        }
        .buttonStyle(.plain)
        .onHover { hovered = $0 }
        .animation(.easeOut(duration: 0.12), value: hovered)
        .accessibilityLabel(badge.map { "\(tab.title)，\($0)" } ?? tab.title)
        .accessibilityAddTraits(active ? .isSelected : [])

        if let shortcutDigit {
            button.keyboardShortcut(KeyEquivalent(shortcutDigit), modifiers: .command)
        } else {
            button
        }
    }
}

private struct SidebarTrafficDock: View {
    @EnvironmentObject private var appState: AppState
    @EnvironmentObject private var telemetry: TelemetryStore

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 12, style: .continuous)
        VStack(alignment: .leading, spacing: 9) {
            HStack(spacing: 7) {
                Circle()
                    .fill(coreDotColor)
                    .frame(width: 8, height: 8)
                Text(coreLabel)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                    .lineLimit(1)
                Spacer(minLength: 0)
            }

            if appState.status.running && telemetry.trafficHistory.count > 1 {
                MiniSparkline(samples: telemetry.trafficHistory)
                    .frame(height: 32)
            }

            HStack(spacing: 4) {
                Label(ByteFormat.rate(telemetry.traffic.down), systemImage: "arrow.down")
                    .font(.system(size: 11.5, weight: .medium).monospacedDigit())
                    .foregroundStyle(EgressTheme.accentText)
                    .contentTransition(.numericText())
                    .minimumScaleFactor(0.82)
                Spacer(minLength: 2)
                Label(ByteFormat.rate(telemetry.traffic.up), systemImage: "arrow.up")
                    .font(.system(size: 11.5, weight: .medium).monospacedDigit())
                    .foregroundStyle(EgressTheme.teal)
                    .contentTransition(.numericText())
                    .minimumScaleFactor(0.82)
            }
            .lineLimit(1)
        }
        .padding(12)
        .background(EgressTheme.bentoSurface, in: shape)
        .overlay {
            shape.strokeBorder(EgressTheme.border, lineWidth: 1)
        }
    }

    private var coreDotColor: Color {
        if !appState.connected { return .red }
        let st = appState.status
        if st.proxyRunning { return EgressTheme.teal }
        if st.running && st.tailscale.enabled {
            return st.tailscale.state == "connected" ? EgressTheme.teal : .orange
        }
        return .orange
    }

    private var coreLabel: String {
        if !appState.connected { return "后台已断开" }
        let st = appState.status
        let tsConnected = st.tailscale.enabled && st.tailscale.state == "connected"
        if st.proxyRunning && tsConnected { return "代理 + 组网" }
        if st.proxyRunning { return "代理运行中" }
        if st.running && st.tailscale.enabled {
            return tsConnected ? "Tailscale 运行中" : "Tailscale 连接中"
        }
        return "已停止"
    }
}

private struct MiniSparkline: View {
    let samples: [TrafficSample]

    var body: some View {
        Canvas { ctx, size in
            guard samples.count > 1 else { return }
            let peak = max(1024.0, Double(samples.map { max($0.up, $0.down) }.max() ?? 1024))
            let downPath = strokePath(values: samples.map { Double($0.down) / peak }, size: size)
            let upPath = strokePath(values: samples.map { Double($0.up) / peak }, size: size)
            ctx.stroke(upPath, with: .color(EgressTheme.teal.opacity(0.75)), lineWidth: 1.2)
            ctx.stroke(downPath, with: .color(EgressTheme.accent), lineWidth: 1.5)
        }
        .accessibilityHidden(true)
    }

    private func strokePath(values: [Double], size: CGSize) -> Path {
        var path = Path()
        guard values.count > 1 else { return path }
        let stepX = size.width / CGFloat(values.count - 1)
        let padY: CGFloat = 2
        let h = max(1, size.height - padY * 2)
        for (idx, val) in values.enumerated() {
            let x = CGFloat(idx) * stepX
            let y = size.height - padY - CGFloat(min(1, max(0, val))) * h
            if idx == 0 {
                path.move(to: CGPoint(x: x, y: y))
            } else {
                path.addLine(to: CGPoint(x: x, y: y))
            }
        }
        return path
    }
}
