import AppKit
import SwiftUI

struct MenuBarView: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.openWindow) private var openWindow
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback
    @Environment(\.egressIsOffscreenPreview) private var isOffscreenPreview

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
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
            modePickerSection
            togglesSection
            if let selector = appState.primarySelectorGroup {
                quickSelectorSection(selector)
            }
            if let available = appState.updateState.available {
                Button {
                    AppDockPolicy.apply(AppDockPolicy.showInDock)
                    appState.selectedTab = .settings
                    openWindow(id: "main")
                    NSApp.activate(ignoringOtherApps: true)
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
        .frame(width: 340)
        .background(EgressTheme.canvas)
        .onAppear { appState.setMenuBarVisible(true) }
        .onDisappear { appState.setMenuBarVisible(false) }
        .onReceive(NotificationCenter.default.publisher(for: AppDockPolicy.openMainWindowNotification)) { _ in
            openWindow(id: "main")
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    private var headerSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                AppBrandIcon(size: 28)
                VStack(alignment: .leading, spacing: 1) {
                    Text("Egresscope")
                        .font(.system(size: 16, weight: .bold, design: .rounded))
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
                Spacer()
                StatusPill(
                    label: appState.status.privileged ? "Service" : "User",
                    symbol: appState.status.privileged ? "lock.open.fill" : "person.fill",
                    tone: appState.status.privileged ? .green : .orange
                )
            }

            MenuBarTrafficStrip()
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
        return VStack(spacing: 8) {
            HStack {
                VStack(alignment: .leading, spacing: 1) {
                    Text("系统代理")
                        .font(.system(size: 14.5, weight: .medium))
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
                            .font(.system(size: 14.5, weight: .medium))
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
                        .font(.system(size: 14.5, weight: .medium))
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
        .padding(11)
        .glassPanel(cornerRadius: 14)
    }

    private func quickSelectorSection(_ group: ProxyNode) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(group.name)
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(EgressTheme.secondaryText)
                Spacer()
                if let now = group.now {
                    Text(now)
                        .font(.caption)
                        .lineLimit(1)
                        .foregroundStyle(EgressTheme.primaryText)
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
        .glassPanel(cornerRadius: 12)
    }

    private var footerButtons: some View {
        GlassCluster(spacing: 8) {
            Button {
                AppDockPolicy.apply(AppDockPolicy.showInDock)
                openWindow(id: "main")
                NSApp.activate(ignoringOtherApps: true)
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
                AppDockPolicy.apply(AppDockPolicy.showInDock)
                appState.selectedTab = .settings
                openWindow(id: "main")
                NSApp.activate(ignoringOtherApps: true)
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

private struct MenuBarTrafficStrip: View {
    @EnvironmentObject private var telemetry: TelemetryStore

    var body: some View {
        HStack {
            Label(ByteFormat.rate(telemetry.traffic.down), systemImage: "arrow.down")
                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(EgressTheme.accentText)
                .contentTransition(.numericText())
            Spacer()
            Label(ByteFormat.rate(telemetry.traffic.up), systemImage: "arrow.up")
                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(EgressTheme.teal)
                .contentTransition(.numericText())
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .glassPanel(cornerRadius: 10)
    }
}
