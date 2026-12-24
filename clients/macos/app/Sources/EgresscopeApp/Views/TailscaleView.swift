import AppKit
import SwiftUI

@MainActor
enum TailscaleUpstreamHelper {
    static func options(for appState: AppState, includeInherit: Bool) -> [EgressPickerOption<String>] {
        var opts: [EgressPickerOption<String>] = []
        if includeInherit {
            let globalLabel = appState.status.settings.tailscale.defaultUpstream.isEmpty
                || appState.status.settings.tailscale.defaultUpstream.caseInsensitiveCompare("DIRECT") == .orderedSame
                ? "跟随全局（直连）"
                : "跟随全局（\(appState.status.settings.tailscale.defaultUpstream)）"
            opts.append(.init(globalLabel, value: ""))
        }
        opts.append(.init("直连 (DIRECT)", value: includeInherit ? "DIRECT" : ""))

        var seen: Set<String> = ["", "DIRECT", "direct", "GLOBAL", "Tailscale", "🌐 Tailscale"]
        let preferred = ["🚀 节点选择", "🔧 手动切换"]
        for name in preferred where appState.proxies[name] != nil || !seen.contains(name) {
            if seen.insert(name).inserted {
                opts.append(.init(name, value: name))
            }
        }
        for group in appState.sortedProxyGroups {
            guard group.type == "Selector",
                  !group.name.hasPrefix("🛑"),
                  !group.name.hasPrefix("🍃"),
                  seen.insert(group.name).inserted else {
                continue
            }
            opts.append(.init(group.name, value: group.name))
        }
        return opts
    }
}

struct TailscaleView: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.colorScheme) private var colorScheme

    @State private var enabled: Bool = false
    @State private var hostname: String = ""
    @State private var authKey: String = ""
    @State private var clearAuthKey: Bool = false
    @State private var controlUrl: String = ""
    @State private var exitNode: String = ""
    @State private var exitNodeAllowLan: Bool = false
    @State private var acceptRoutes: Bool = true
    @State private var acceptDns: Bool = true
    @State private var ephemeral: Bool = false
    @State private var defaultUpstream: String = ""
    @State private var extraRoutesText: String = ""
    @State private var showAdvanced: Bool = false
    @State private var showOfflinePeers: Bool = false
    @State private var showLogoutConfirm: Bool = false
    @State private var copiedKey: String?
    @State private var expandedPeerID: String?
    @State private var pingingPeerIDs: Set<String> = []
    @State private var pingResults: [String: TailscalePingResult] = [:]
    @State private var initialized: Bool = false

    private var runtime: TailscaleRuntime { appState.status.tailscale }
    private var savedConfig: TailscaleConfig { appState.status.settings.tailscale }
    private var onlinePeers: [MeshPeer] { runtime.peers.filter(\.online) }
    private var offlinePeers: [MeshPeer] { runtime.peers.filter { !$0.online } }
    private var exitCapablePeers: [MeshPeer] {
        onlinePeers.filter(\.exitOption)
    }

    var body: some View {
        ScrollView(.vertical, showsIndicators: true) {
            VStack(spacing: 14) {
                statusCard
                stateBanner
                if runtime.state == "connected" {
                    peersCard
                }
                profileUpstreamCard
                configCard
            }
            .frame(maxWidth: EgressTheme.contentWidth)
            .frame(maxWidth: .infinity)
            .padding(.horizontal, EgressTheme.inset)
            .padding(.top, 4)
            .padding(.bottom, 26)
        }
        .egressScrollEdgeEffect()
        .onAppear { syncFromState(force: !initialized) }
        .onChange(of: appState.status.settings.tailscale) { _, _ in
            syncFromState(force: true)
        }
        .alert("退出 Tailscale 登录", isPresented: $showLogoutConfirm) {
            Button("取消", role: .cancel) {}
            Button("退出登录", role: .destructive) {
                Task { await appState.logoutTailscale() }
            }
        } message: {
            Text("将先清除已保存的 Auth Key，向控制面注销当前节点并清空本地状态，之后需要重新授权加入 Tailnet。")
        }
    }

    // MARK: - Card 1: Status & Self Device

    private var statusCard: some View {
        let displayHost = (runtime.selfPeer?.name.isEmpty == false ? runtime.selfPeer?.name : nil) ?? runtime.hostname
        let primaryIP = runtime.selfPeer?.primaryIPv4 ?? (runtime.tailscaleIp.isEmpty ? nil : runtime.tailscaleIp)
        let selfDNS = runtime.state == "connected" ? (runtime.selfPeer?.dnsName ?? "") : ""
        let showExitSwitcher = runtime.state == "connected" && (!exitCapablePeers.isEmpty || !runtime.exitNode.isEmpty)

        return VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 12) {
                FeatureIcon(
                    symbol: "network.badge.shield.half.filled",
                    tone: statusTone,
                    size: 42
                )
                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 8) {
                        Text("内置 Tailscale")
                            .font(.system(size: 18, weight: .bold, design: .rounded))
                            .foregroundStyle(EgressTheme.primaryText)
                        StatusPill(label: statusLabel, symbol: statusSymbol, tone: statusTone)
                        if !runtime.tailnetName.isEmpty {
                            Text(runtime.tailnetName)
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(EgressTheme.secondaryText)
                                .lineLimit(1)
                                .padding(.horizontal, 8)
                                .padding(.vertical, 3)
                                .background(EgressTheme.bentoInsetSurface, in: Capsule())
                        }
                    }
                    HStack(spacing: 12) {
                        let hostAlreadyInDNS = !selfDNS.isEmpty && !displayHost.isEmpty
                            && selfDNS.lowercased().hasPrefix(displayHost.lowercased() + ".")
                        if !displayHost.isEmpty && !hostAlreadyInDNS {
                            Label(displayHost, systemImage: "desktopcomputer")
                                .font(.system(size: 12.5, weight: .medium))
                                .foregroundStyle(EgressTheme.secondaryText)
                                .fixedSize(horizontal: true, vertical: false)
                        }
                        if let ip = primaryIP, !ip.isEmpty {
                            copyableChip(id: "self-ip", text: ip, monospaced: true, accent: true)
                                .fixedSize(horizontal: true, vertical: false)
                        }
                        if !selfDNS.isEmpty {
                            copyableChip(id: "self-dns", text: selfDNS, monospaced: true, accent: false)
                        }
                        Label("上游：\(effectiveUpstreamLabel)", systemImage: "arrow.triangle.branch")
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .fixedSize(horizontal: true, vertical: false)
                    }
                    .lineLimit(1)
                }
                .layoutPriority(1)

                Spacer(minLength: 8)

                HStack(spacing: 10) {
                    if runtime.enabled && (runtime.state == "error" || runtime.state == "stopped") {
                        Button("重试连接") {
                            Task { await appState.retryTailscaleConnect() }
                        }
                        .secondaryGlassButton()
                        .controlSize(.small)
                        .disabled(!appState.connected)
                    }
                    if runtime.state == "connected" {
                        Button("退出登录") {
                            showLogoutConfirm = true
                        }
                        .secondaryGlassButton(destructive: true)
                        .controlSize(.small)
                        .disabled(!appState.connected)
                    }
                    Toggle("启用 Tailscale", isOn: Binding(
                        get: { savedConfig.enabled },
                        set: { next in
                            enabled = next
                            Task { await save(overrideEnabled: next) }
                        }
                    ))
                    .toggleStyle(.egressSwitch(showsLabel: false))
                    .disabled(!appState.connected)
                }
                .fixedSize()
            }

            if showExitSwitcher {
                Divider().overlay(EgressTheme.divider)
                HStack(spacing: 10) {
                    Label("出口节点", systemImage: "point.topleft.down.to.point.bottomright.curvepath")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(EgressTheme.primaryText)
                    if appState.switchingExitNode {
                        ProgressView().controlSize(.small)
                    }
                    Spacer(minLength: 8)
                    EgressMenuPicker(
                        title: "Tailscale 出口节点",
                        selection: Binding(
                            get: { runtime.exitNode },
                            set: { next in
                                guard next != runtime.exitNode else { return }
                                Task { await appState.setTailscaleExitNode(next) }
                            }
                        ),
                        options: exitNodePickerOptions
                    )
                    .frame(width: 240)
                    .disabled(!appState.connected || appState.switchingExitNode)
                }
            }

            if runtime.state == "error", !runtime.message.isEmpty {
                HStack(spacing: 8) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .foregroundStyle(.orange)
                    Text(runtime.message)
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(2)
                        .textSelection(.enabled)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            }
        }
        .padding(18)
        .bentoCard(cornerRadius: 18)
    }

    // MARK: - State Banners

    @ViewBuilder
    private var stateBanner: some View {
        if savedConfig.enabled && !appState.status.privileged {
            HStack(spacing: 12) {
                FeatureIcon(symbol: "lock.shield.fill", tone: .orange, size: 36)
                VStack(alignment: .leading, spacing: 2) {
                    Text("安装 Service Mode 以开启独立组网通道")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                    Text("无需开启全局代理或 TUN，也能原生 ping Tailscale IP 并解析 MagicDNS（可与 Surge 共存）。")
                        .font(.system(size: 12))
                        .foregroundStyle(EgressTheme.secondaryText)
                }
                Spacer(minLength: 8)
                Button("安装服务") {
                    Task { await appState.installServiceMode(enableTUNAfterward: false) }
                }
                .primaryGlassButton()
                .controlSize(.regular)
            }
            .padding(14)
            .bentoCard(cornerRadius: 16)
        } else if savedConfig.enabled && appState.status.tunInterfaceActive && appState.status.tunScope == "tailscale" {
            let dev = appState.status.tunDevice.isEmpty ? "utun" : appState.status.tunDevice
            HStack(spacing: 10) {
                Image(systemName: "checkmark.shield.fill")
                    .foregroundStyle(EgressTheme.teal)
                Text(
                    appState.status.proxyRunning
                        ? "独立组网通道已就绪（\(dev)）：仅接管 Tailscale 网段与 MagicDNS，公网流量按代理策略执行。"
                        : "Tailscale 独立组网运行中（\(dev)）：网络代理已关闭，公网流量保持直连，可与 Surge 共存。"
                )
                    .font(.system(size: 12.5))
                    .foregroundStyle(EgressTheme.secondaryText)
                Spacer()
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .background(EgressTheme.teal.opacity(0.10), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        }
        switch runtime.state {
        case "needs_login":
            needsLoginBanner
        case "needs_approval":
            needsApprovalBanner
        default:
            EmptyView()
        }
    }

    private var needsLoginBanner: some View {
        HStack(spacing: 14) {
            FeatureIcon(symbol: "person.badge.key.fill", tone: EgressTheme.accent, size: 40)
            if !runtime.authUrl.isEmpty {
                VStack(alignment: .leading, spacing: 2) {
                    Text("等待浏览器授权")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                    Text(runtime.authUrl)
                        .font(.system(size: 12, design: .monospaced))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
                Spacer(minLength: 10)
                GlassCluster(spacing: 8) {
                    Button("刷新链接") {
                        Task { await appState.requestTailscaleLogin() }
                    }
                    .secondaryGlassButton()
                    .controlSize(.regular)
                    .disabled(!appState.connected || runtime.loginState == "fetching")

                    Button(copiedKey == "auth-url" ? "已复制" : "复制链接") {
                        triggerCopy(id: "auth-url", value: runtime.authUrl)
                    }
                    .secondaryGlassButton()
                    .controlSize(.regular)

                    Button {
                        if let url = URL(string: runtime.authUrl) {
                            NSWorkspace.shared.open(url)
                        }
                    } label: {
                        Label("打开浏览器登录", systemImage: "safari")
                    }
                    .primaryGlassButton()
                    .controlSize(.regular)
                }
                .fixedSize()
            } else if runtime.loginState == "fetching" {
                HStack(spacing: 10) {
                    ProgressView().controlSize(.small)
                    Text("正在获取登录链接...")
                        .font(.system(size: 14.5, weight: .medium))
                        .foregroundStyle(EgressTheme.primaryText)
                }
                Spacer()
            } else {
                VStack(alignment: .leading, spacing: 2) {
                    Text("需要登录 Tailscale")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                    if !runtime.loginError.isEmpty {
                        Text(runtime.loginError)
                            .font(.system(size: 12, design: .monospaced))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(2)
                    }
                }
                Spacer(minLength: 10)
                Button("获取登录链接") {
                    Task { await appState.requestTailscaleLogin() }
                }
                .primaryGlassButton()
                .controlSize(.regular)
                .disabled(!appState.connected)
            }
        }
        .padding(16)
        .background(EgressTheme.accent.opacity(colorScheme == .dark ? 0.16 : 0.09), in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .strokeBorder(EgressTheme.accent.opacity(0.32), lineWidth: 1)
        }
    }

    private var needsApprovalBanner: some View {
        HStack(spacing: 14) {
            FeatureIcon(symbol: "checkmark.shield.fill", tone: .orange, size: 40)
            VStack(alignment: .leading, spacing: 2) {
                Text("等待管理员审批")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                if !runtime.hostname.isEmpty {
                    Text(runtime.hostname)
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(1)
                }
            }
            Spacer(minLength: 10)
            Button("刷新状态") {
                Task { await appState.retryTailscaleConnect() }
            }
            .secondaryGlassButton()
            .controlSize(.regular)
            .disabled(!appState.connected)
        }
        .padding(16)
        .background(Color.orange.opacity(colorScheme == .dark ? 0.16 : 0.10), in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .strokeBorder(Color.orange.opacity(0.32), lineWidth: 1)
        }
    }

    // MARK: - Card 2: Tailnet Peers

    private var peersCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("Tailnet 设备")
                    .font(.system(size: 15.5, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                Spacer()
                Text("\(onlinePeers.count) 在线 · \(runtime.peers.count) 总计")
                    .font(.system(size: 12, weight: .medium).monospacedDigit())
                    .foregroundStyle(EgressTheme.tertiaryText)
            }

            if runtime.peers.isEmpty {
                HStack(spacing: 8) {
                    Image(systemName: "network.slash")
                        .foregroundStyle(EgressTheme.tertiaryText)
                    Text("Tailnet 中暂无其他设备")
                        .font(.system(size: 13))
                        .foregroundStyle(EgressTheme.secondaryText)
                }
                .padding(12)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            } else {
                if !onlinePeers.isEmpty {
                    peerListBox(onlinePeers)
                }

                if !offlinePeers.isEmpty {
                    Button {
                        withAnimation(.easeOut(duration: 0.16)) { showOfflinePeers.toggle() }
                    } label: {
                        HStack(spacing: 6) {
                            Image(systemName: showOfflinePeers ? "chevron.down" : "chevron.right")
                                .font(.system(size: 11, weight: .semibold))
                            Text("离线设备 (\(offlinePeers.count))")
                                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                        }
                        .foregroundStyle(EgressTheme.tertiaryText)
                        .padding(.top, 2)
                    }
                    .buttonStyle(.plain)

                    if showOfflinePeers {
                        peerListBox(offlinePeers)
                    }
                }
            }
        }
        .padding(18)
        .bentoCard(cornerRadius: 18)
    }

    private func peerListBox(_ peers: [MeshPeer]) -> some View {
        VStack(spacing: 0) {
            ForEach(Array(peers.enumerated()), id: \.element.id) { idx, peer in
                peerRow(peer)
                if idx < peers.count - 1 {
                    rowDivider
                }
            }
        }
        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private func peerRow(_ peer: MeshPeer) -> some View {
        let expanded = expandedPeerID == peer.id
        let isActiveExit = peer.isExitNode || (!runtime.exitNode.isEmpty && runtime.exitNode == peer.id)
        let shortName = peer.displayName(in: runtime.magicDnsSuffix)

        return VStack(alignment: .leading, spacing: 0) {
            Button {
                withAnimation(.easeOut(duration: 0.16)) {
                    expandedPeerID = expanded ? nil : peer.id
                }
            } label: {
                HStack(spacing: 10) {
                    Circle()
                        .fill(peer.online ? Color.green : EgressTheme.tertiaryText.opacity(0.45))
                        .frame(width: 8, height: 8)
                    Image(systemName: osSymbol(peer.os))
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(peer.online ? EgressTheme.secondaryText : EgressTheme.tertiaryText)
                        .frame(width: 18)
                    Text(shortName)
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(peer.online ? EgressTheme.primaryText : EgressTheme.secondaryText)
                        .lineLimit(1)

                    if isActiveExit {
                        miniBadge("当前出口", tone: .green)
                    } else if peer.exitOption {
                        miniBadge("可选出口", tone: EgressTheme.accent)
                    }
                    if !peer.routes.isEmpty {
                        miniBadge("\(peer.routes.count) 条路由", tone: EgressTheme.teal)
                    }

                    Spacer(minLength: 8)

                    if let ip = peer.primaryIPv4 {
                        Text(ip)
                            .font(.system(size: 12, design: .monospaced))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(1)
                    }
                    Image(systemName: expanded ? "chevron.down" : "chevron.right")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.tertiaryText)
                        .frame(width: 12)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 9.5)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if expanded {
                peerDetailPanel(peer, isActiveExit: isActiveExit)
                    .padding(.horizontal, 14)
                    .padding(.bottom, 12)
            }
        }
    }

    private func peerDetailPanel(_ peer: MeshPeer, isActiveExit: Bool) -> some View {
        let isPinging = pingingPeerIDs.contains(peer.id)
        let pingRes = pingResults[peer.id]

        return VStack(alignment: .leading, spacing: 8) {
            Divider().overlay(EgressTheme.divider)

            HStack(alignment: .top, spacing: 18) {
                VStack(alignment: .leading, spacing: 5) {
                    if !peer.dnsName.isEmpty {
                        detailCopyLine(id: "\(peer.id)-dns", label: "MagicDNS", value: peer.dnsName)
                    }
                    if !peer.addrs.isEmpty {
                        detailCopyLine(id: "\(peer.id)-ips", label: "IP", value: peer.addrs.joined(separator: ", "))
                    }
                    if !peer.routes.isEmpty {
                        detailCopyLine(id: "\(peer.id)-routes", label: "路由", value: peer.routes.joined(separator: ", "))
                    }
                }
                Spacer(minLength: 10)
                VStack(alignment: .trailing, spacing: 5) {
                    if peer.rxBytes > 0 || peer.txBytes > 0 {
                        Text("↓ \(ByteFormat.bytes(peer.rxBytes))  ↑ \(ByteFormat.bytes(peer.txBytes))")
                            .font(.system(size: 11.5, design: .monospaced))
                            .foregroundStyle(EgressTheme.secondaryText)
                    }
                    if !peer.lastSeen.isEmpty {
                        Text("最近在线：\(formatRelativeTime(peer.lastSeen))")
                            .font(.system(size: 11.5))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                    if !peer.keyExpiry.isEmpty {
                        Text("密钥到期：\(formatShortDate(peer.keyExpiry))")
                            .font(.system(size: 11.5))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                }
            }
            .padding(.top, 4)

            HStack(spacing: 10) {
                if let ip = peer.primaryIPv4 {
                    Button {
                        Task { await runPing(peerID: peer.id, addr: ip) }
                    } label: {
                        HStack(spacing: 5) {
                            if isPinging {
                                ProgressView().controlSize(.mini)
                            } else {
                                Image(systemName: "waveform.path.ecg")
                            }
                            Text(isPinging ? "测速中..." : "Ping 测速")
                        }
                    }
                    .secondaryGlassButton()
                    .controlSize(.small)
                    .disabled(isPinging || !appState.connected)
                }

                if let pingRes {
                    pingBadge(pingRes)
                }

                Spacer(minLength: 8)

                if peer.exitOption || isActiveExit {
                    Button(isActiveExit ? "取消出口" : "设为出口") {
                        Task { await appState.setTailscaleExitNode(isActiveExit ? "" : peer.id) }
                    }
                    .secondaryGlassButton()
                    .controlSize(.small)
                    .disabled(!appState.connected || appState.switchingExitNode || (!peer.online && !isActiveExit))
                }
            }
            .padding(.top, 2)
        }
    }

    private func detailCopyLine(id: String, label: String, value: String) -> some View {
        HStack(spacing: 6) {
            Text(label)
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(EgressTheme.tertiaryText)
                .frame(minWidth: 58, alignment: .leading)
            copyableChip(id: id, text: value, monospaced: true, accent: false)
        }
    }

    private func pingBadge(_ res: TailscalePingResult) -> some View {
        let label: String
        let tone: Color
        if !res.error.isEmpty {
            label = res.error
            tone = EgressTheme.destructive
        } else {
            let ms = res.latencyMs < 1 ? String(format: "%.1f ms", res.latencyMs) : "\(Int(res.latencyMs.rounded())) ms"
            switch res.path {
            case "direct":
                label = res.via.isEmpty ? "直连 \(ms)" : "直连 \(ms) · \(res.via)"
                tone = .green
            case "peer":
                label = res.via.isEmpty ? "节点中继 \(ms)" : "节点中继 \(ms) · \(res.via)"
                tone = EgressTheme.teal
            default:
                label = res.via.isEmpty ? "中继 \(ms)" : "中继 \(ms) · \(res.via.uppercased())"
                tone = .orange
            }
        }
        return Text(label)
            .font(.system(size: 11.5, weight: .medium, design: .monospaced))
            .foregroundStyle(tone)
            .lineLimit(1)
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(tone.opacity(0.13), in: Capsule())
    }

    private func runPing(peerID: String, addr: String) async {
        pingingPeerIDs.insert(peerID)
        defer { pingingPeerIDs.remove(peerID) }
        let res = await appState.pingTailscalePeer(addr)
        pingResults[peerID] = res
    }

    // MARK: - Card 3: Per-Profile Upstream

    private var profileUpstreamCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("按配置指定上游")
                    .font(.system(size: 15.5, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                Spacer()
                Text("\(appState.profiles.count) 个配置")
                    .font(.system(size: 12, weight: .medium).monospacedDigit())
                    .foregroundStyle(EgressTheme.tertiaryText)
            }

            if appState.profiles.isEmpty {
                HStack(spacing: 8) {
                    Image(systemName: "tray")
                        .foregroundStyle(EgressTheme.tertiaryText)
                    Text("尚未导入订阅配置，当前将直接使用全局默认上游")
                        .font(.system(size: 13))
                        .foregroundStyle(EgressTheme.secondaryText)
                }
                .padding(12)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            } else {
                let options = TailscaleUpstreamHelper.options(for: appState, includeInherit: true)
                VStack(spacing: 0) {
                    ForEach(Array(appState.profiles.enumerated()), id: \.element.id) { idx, profile in
                        let isActive = appState.isProfileActive(profile.id)
                        HStack(spacing: 12) {
                            HStack(spacing: 8) {
                                Text(profile.name)
                                    .font(.system(size: 13.5, weight: .semibold))
                                    .foregroundStyle(EgressTheme.primaryText)
                                    .lineLimit(1)
                                if isActive {
                                    miniBadge("使用中", tone: .green)
                                }
                                Text("\(profile.nodeCount) 节点")
                                    .font(.system(size: 11.5).monospacedDigit())
                                    .foregroundStyle(EgressTheme.tertiaryText)
                            }
                            Spacer(minLength: 10)
                            EgressMenuPicker(
                                title: "\(profile.name) Tailscale 上游",
                                selection: Binding(
                                    get: { profile.tailscaleUpstream },
                                    set: { nextUp in
                                        Task {
                                            await appState.updateProfileTailscale(
                                                profile: profile,
                                                upstream: nextUp,
                                                disabled: profile.tailscaleDisabled
                                            )
                                        }
                                    }
                                ),
                                options: mergedOptions(base: options, current: profile.tailscaleUpstream)
                            )
                            .frame(width: 220)
                            .disabled(profile.tailscaleDisabled || !appState.connected)

                            Toggle("启用", isOn: Binding(
                                get: { !profile.tailscaleDisabled },
                                set: { isOn in
                                    Task {
                                        await appState.updateProfileTailscale(
                                            profile: profile,
                                            upstream: profile.tailscaleUpstream,
                                            disabled: !isOn
                                        )
                                    }
                                }
                            ))
                            .toggleStyle(.egressSwitch(showsLabel: false))
                            .disabled(!appState.connected)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 10)

                        if idx < appState.profiles.count - 1 {
                            rowDivider
                        }
                    }
                }
                .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            }
        }
        .padding(18)
        .bentoCard(cornerRadius: 18)
    }

    // MARK: - Card 4: Node & Network Settings

    private var configCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Text("节点与网络设置")
                    .font(.system(size: 15.5, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                Spacer()
                Button("应用") {
                    Task { await save(overrideEnabled: nil) }
                }
                .primaryGlassButton()
                .controlSize(.small)
                .disabled(!appState.connected)
            }

            VStack(spacing: 0) {
                settingRow("节点名称") {
                    styledTextField("默认本机主机名", text: $hostname)
                        .frame(width: 240)
                }
                rowDivider
                settingRow("Auth Key") {
                    HStack(spacing: 8) {
                        SecureField(savedConfig.authKeyConfigured && !clearAuthKey ? "已保存，留空保持不变" : "留空则使用浏览器 OAuth 登录", text: $authKey)
                            .textFieldStyle(.plain)
                            .font(.system(size: 13))
                            .foregroundStyle(EgressTheme.primaryText)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 7)
                            .background(EgressTheme.bentoSurface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                            .overlay {
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .strokeBorder(EgressTheme.controlBorder, lineWidth: 1)
                            }
                            .frame(width: 240)
                            .onChange(of: authKey) { _, val in
                                if !val.isEmpty { clearAuthKey = false }
                            }
                        if savedConfig.authKeyConfigured && !clearAuthKey {
                            Button("清除") {
                                authKey = ""
                                clearAuthKey = true
                            }
                            .secondaryGlassButton(destructive: true)
                            .controlSize(.small)
                        }
                    }
                }
                rowDivider
                settingRow("默认上游出口") {
                    let base = TailscaleUpstreamHelper.options(for: appState, includeInherit: false)
                    EgressMenuPicker(
                        title: "默认上游出口",
                        selection: $defaultUpstream,
                        options: mergedOptions(base: base, current: defaultUpstream)
                    )
                    .frame(width: 240)
                }
                rowDivider
                settingRow("接收子网路由") {
                    Toggle("接收子网路由", isOn: $acceptRoutes)
                        .toggleStyle(.egressSwitch(showsLabel: false))
                }
                rowDivider
                settingRow("MagicDNS") {
                    Toggle("MagicDNS", isOn: $acceptDns)
                        .toggleStyle(.egressSwitch(showsLabel: false))
                }
            }
            .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))

            Button {
                withAnimation(.easeOut(duration: 0.16)) { showAdvanced.toggle() }
            } label: {
                HStack(spacing: 6) {
                    Image(systemName: showAdvanced ? "chevron.down" : "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                    Text("高级选项")
                        .font(.system(size: 13, weight: .semibold))
                }
                .foregroundStyle(EgressTheme.secondaryText)
            }
            .buttonStyle(.plain)

            if showAdvanced {
                VStack(spacing: 0) {
                    settingRow("Control URL") {
                        styledTextField("Headscale 地址（可选）", text: $controlUrl)
                            .frame(width: 260)
                    }
                    rowDivider
                    settingRow("Exit Node") {
                        styledTextField("出口节点 ID 或 IP（可选）", text: $exitNode)
                            .frame(width: 260)
                    }
                    rowDivider
                    settingRow("Exit Node 允许局域网") {
                        Toggle("Exit Node 允许局域网", isOn: $exitNodeAllowLan)
                            .toggleStyle(.egressSwitch(showsLabel: false))
                            .disabled(exitNode.trimmingCharacters(in: .whitespaces).isEmpty && runtime.exitNode.isEmpty)
                    }
                    rowDivider
                    settingRow("临时节点 (Ephemeral)") {
                        Toggle("临时节点", isOn: $ephemeral)
                            .toggleStyle(.egressSwitch(showsLabel: false))
                    }
                    rowDivider
                    settingRow("额外路由 (CIDR/域名)") {
                        styledTextField("逗号分隔，如 10.20.0.0/16, corp.internal", text: $extraRoutesText)
                            .frame(width: 260)
                    }
                }
                .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            }
        }
        .padding(18)
        .bentoCard(cornerRadius: 18)
    }

    // MARK: - Helpers

    private func copyableChip(id: String, text: String, monospaced: Bool, accent: Bool) -> some View {
        let isCopied = copiedKey == id
        return Button {
            triggerCopy(id: id, value: text)
        } label: {
            Label(isCopied ? "已复制" : text, systemImage: isCopied ? "checkmark" : "doc.on.doc")
                .font(.system(size: 12, weight: .medium, design: monospaced ? .monospaced : .default))
                .foregroundStyle(isCopied ? .green : (accent ? EgressTheme.accentText : EgressTheme.secondaryText))
                .lineLimit(1)
                .truncationMode(.middle)
        }
        .buttonStyle(.plain)
    }

    private func miniBadge(_ text: String, tone: Color) -> some View {
        Text(text)
            .font(.system(size: 10.5, weight: .semibold))
            .foregroundStyle(tone)
            .lineLimit(1)
            .padding(.horizontal, 6.5)
            .padding(.vertical, 2)
            .background(tone.opacity(0.14), in: Capsule())
    }

    private func settingRow<Content: View>(_ label: String, @ViewBuilder content: () -> Content) -> some View {
        HStack(spacing: 12) {
            Text(label)
                .font(.system(size: 13.5, weight: .medium))
                .foregroundStyle(EgressTheme.primaryText)
            Spacer(minLength: 8)
            content()
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9.5)
    }

    private var rowDivider: some View {
        Divider().overlay(EgressTheme.divider).padding(.horizontal, 12)
    }

    private func styledTextField(_ placeholder: String, text: Binding<String>) -> some View {
        TextField(placeholder, text: text)
            .textFieldStyle(.plain)
            .font(.system(size: 13))
            .foregroundStyle(EgressTheme.primaryText)
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .background(EgressTheme.bentoSurface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(EgressTheme.controlBorder, lineWidth: 1)
            }
    }

    private var exitNodePickerOptions: [EgressPickerOption<String>] {
        var opts: [EgressPickerOption<String>] = [.init("不使用", value: "")]
        var seen: Set<String> = [""]
        for peer in exitCapablePeers {
            if seen.insert(peer.id).inserted {
                let name = peer.displayName(in: runtime.magicDnsSuffix)
                let label = peer.primaryIPv4.map { "\(name) (\($0))" } ?? name
                opts.append(.init(label, value: peer.id))
            }
        }
        if !runtime.exitNode.isEmpty && !seen.contains(runtime.exitNode) {
            let match = runtime.peers.first(where: { $0.id == runtime.exitNode })
            let label = match.map { "\($0.displayName(in: runtime.magicDnsSuffix))（离线）" } ?? runtime.exitNode
            opts.append(.init(label, value: runtime.exitNode))
        }
        return opts
    }

    private func mergedOptions(base: [EgressPickerOption<String>], current: String) -> [EgressPickerOption<String>] {
        if current.isEmpty || base.contains(where: { $0.value == current }) {
            return base
        }
        return base + [.init(current, value: current)]
    }

    private func osSymbol(_ os: String) -> String {
        switch os.lowercased() {
        case "macos", "darwin": return "laptopcomputer"
        case "ios": return "iphone"
        case "ipados": return "ipad"
        case "linux": return "server.rack"
        case "windows": return "pc"
        case "android": return "smartphone"
        default: return "network"
        }
    }

    private var statusLabel: String {
        switch runtime.state {
        case "connected": return "已连接"
        case "needs_login": return "待登录"
        case "needs_approval": return "等待审批"
        case "starting": return "连接中"
        case "stopped": return "已停止"
        case "error": return "异常"
        default: return savedConfig.enabled ? "已停用" : "未启用"
        }
    }

    private var statusSymbol: String {
        switch runtime.state {
        case "connected": return "checkmark.circle.fill"
        case "needs_login": return "key.fill"
        case "needs_approval": return "checkmark.shield.fill"
        case "starting": return "clock.fill"
        case "stopped": return "pause.circle.fill"
        case "error": return "exclamationmark.triangle.fill"
        default: return "minus.circle.fill"
        }
    }

    private var statusTone: Color {
        switch runtime.state {
        case "connected": return .green
        case "needs_login": return EgressTheme.accent
        case "needs_approval": return .orange
        case "starting": return .orange
        case "stopped": return .secondary
        case "error": return EgressTheme.destructive
        default: return .secondary
        }
    }

    private var effectiveUpstreamLabel: String {
        let up = runtime.effectiveUpstream
        if up.isEmpty || up.caseInsensitiveCompare("DIRECT") == .orderedSame {
            return "直连"
        }
        return up
    }

    private static let isoFractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()

    private static let isoStandard: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    private static let relativeFormatter: RelativeDateTimeFormatter = {
        let f = RelativeDateTimeFormatter()
        f.locale = Locale(identifier: "zh_CN")
        f.unitsStyle = .short
        return f
    }()

    private static let shortDateFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "yyyy-MM-dd"
        return f
    }()

    private func parseISO(_ raw: String) -> Date? {
        Self.isoFractional.date(from: raw) ?? Self.isoStandard.date(from: raw)
    }

    private func formatRelativeTime(_ raw: String) -> String {
        guard let date = parseISO(raw) else { return raw }
        return Self.relativeFormatter.localizedString(for: date, relativeTo: Date())
    }

    private func formatShortDate(_ raw: String) -> String {
        guard let date = parseISO(raw) else { return raw }
        return Self.shortDateFormatter.string(from: date)
    }

    private func syncFromState(force: Bool) {
        guard force else { return }
        let cfg = appState.status.settings.tailscale
        enabled = cfg.enabled
        hostname = cfg.hostname
        controlUrl = cfg.controlUrl
        exitNode = cfg.exitNode
        exitNodeAllowLan = cfg.exitNodeAllowLan
        acceptRoutes = cfg.acceptRoutes
        acceptDns = cfg.acceptDns
        ephemeral = cfg.ephemeral
        defaultUpstream = cfg.defaultUpstream.caseInsensitiveCompare("DIRECT") == .orderedSame ? "" : cfg.defaultUpstream
        extraRoutesText = cfg.extraRoutes.joined(separator: ", ")
        authKey = ""
        clearAuthKey = false
        initialized = true
    }

    private func save(overrideEnabled: Bool?) async {
        let routes = extraRoutesText
            .split(whereSeparator: { $0 == "," || $0 == "\n" || $0 == ";" })
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
        let cleanedKey = authKey.trimmingCharacters(in: .whitespacesAndNewlines)
        let payload = TailscaleUpdateRequest(
            enabled: overrideEnabled ?? enabled,
            hostname: hostname.trimmingCharacters(in: .whitespacesAndNewlines),
            authKey: cleanedKey.isEmpty ? nil : cleanedKey,
            clearAuthKey: clearAuthKey,
            controlUrl: controlUrl.trimmingCharacters(in: .whitespacesAndNewlines),
            exitNode: exitNode.trimmingCharacters(in: .whitespacesAndNewlines),
            exitNodeAllowLan: exitNodeAllowLan,
            acceptRoutes: acceptRoutes,
            acceptDns: acceptDns,
            ephemeral: ephemeral,
            defaultUpstream: defaultUpstream,
            extraRoutes: routes
        )
        await appState.saveTailscale(payload)
    }

    private func triggerCopy(id: String, value: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(value, forType: .string)
        copiedKey = id
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
            if copiedKey == id { copiedKey = nil }
        }
    }
}
