import SwiftUI

enum TailscaleUpstreamOptions {
    static func normalize(_ raw: String) -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty || trimmed.caseInsensitiveCompare("DIRECT") == .orderedSame {
            return ""
        }
        return trimmed
    }

    static func build(proxies: [String: ProxyNode], current: String) -> [(label: String, value: String)] {
        var opts: [(label: String, value: String)] = [("直连 (DIRECT)", "")]
        var seen: Set<String> = ["", "DIRECT", "direct", "GLOBAL", "Tailscale", "🌐 Tailscale"]
        let preferred = ["🚀 节点选择", "🔧 手动切换"]
        for name in preferred {
            if seen.insert(name).inserted {
                opts.append((name, name))
            }
        }
        let sortedGroups = proxies.values
            .filter { $0.type == "Selector" && !$0.name.hasPrefix("🛑") && !$0.name.hasPrefix("🍃") }
            .sorted { $0.name < $1.name }
        for group in sortedGroups {
            if seen.insert(group.name).inserted {
                opts.append((group.name, group.name))
            }
        }
        let normalized = normalize(current)
        if !normalized.isEmpty && seen.insert(normalized).inserted {
            opts.append((normalized, normalized))
        }
        return opts
    }
}

struct TailscaleTabView: View {
    @EnvironmentObject private var appState: IOSAppState
    @Environment(\.openURL) private var openURL

    @State private var enabled = false
    @State private var hostname = ""
    @State private var controlUrl = ""
    @State private var authKey = ""
    @State private var defaultUpstream = ""
    @State private var acceptRoutes = true
    @State private var acceptDns = true
    @State private var loadedConfig = false
    @State private var saving = false
    @State private var requestingLogin = false
    @State private var pingResults: [String: String] = [:]

    private var ts: TailscaleRuntime { appState.status.tailscale }
    private var isConnectedState: Bool { ts.state == "connected" }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 12) {
                    statusHeaderCard
                    configCard
                    if ts.enabled && !ts.peers.isEmpty {
                        peersCard
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
            }
            .background(IOSTheme.pageBackground)
            .navigationTitle("Tailscale 组网")
            .navigationBarTitleDisplayMode(.inline)
            .onAppear { syncFromSettings(forceAll: !loadedConfig) }
            .onChange(of: appState.status.settings.tailscale) { _ in
                syncFromSettings(forceAll: !loadedConfig)
            }
        }
    }

    private func syncFromSettings(forceAll: Bool) {
        let cfg = appState.status.settings.tailscale
        enabled = cfg.enabled
        if forceAll || hostname.isEmpty {
            hostname = cfg.hostname
        }
        if forceAll || controlUrl.isEmpty {
            controlUrl = cfg.controlUrl
        }
        defaultUpstream = TailscaleUpstreamOptions.normalize(cfg.defaultUpstream)
        acceptRoutes = cfg.acceptRoutes
        acceptDns = cfg.acceptDns
        loadedConfig = true
    }

    private var statusHeaderCard: some View {
        IOSCard(padding: 14) {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 8) {
                            Text("内置 Tailscale")
                                .font(.headline)
                            StatusPill(
                                text: stateBadgeText,
                                tint: stateBadgeTint
                            )
                        }
                        Text("单 VPN 隧道同时承载代理分流与 Tailscale / Headscale 私有内网")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Toggle("", isOn: Binding(
                        get: { enabled },
                        set: { next in
                            enabled = next
                            Task { await saveConfig(overrideEnabled: next) }
                        }
                    ))
                    .labelsHidden()
                    .tint(IOSTheme.accent)
                    .disabled(saving)
                }

                if ts.enabled {
                    if !ts.tailscaleIp.isEmpty {
                        HStack(spacing: 8) {
                            Text(ts.tailscaleIp)
                                .font(.footnote.weight(.semibold).monospaced())
                                .textSelection(.enabled)
                            if let dns = ts.selfPeer?.dnsName, !dns.isEmpty {
                                Text("· \(dns)")
                                    .font(.caption.monospaced())
                                    .foregroundStyle(.secondary)
                                    .lineLimit(1)
                            }
                        }
                    }

                    if !ts.authUrl.isEmpty {
                        VStack(alignment: .leading, spacing: 8) {
                            Text(ts.authUrl)
                                .font(.caption2.monospaced())
                                .foregroundStyle(.secondary)
                                .lineLimit(2)
                                .truncationMode(.middle)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(8)
                                .background(IOSTheme.subtleFill, in: RoundedRectangle(cornerRadius: 8))

                            if let url = URL(string: ts.authUrl) {
                                Button {
                                    openURL(url)
                                } label: {
                                    Text("在浏览器中完成登录 / 授权")
                                        .font(.subheadline.weight(.semibold))
                                        .frame(maxWidth: .infinity)
                                        .padding(.vertical, 10)
                                        .background(IOSTheme.accent, in: RoundedRectangle(cornerRadius: 10))
                                        .foregroundStyle(.white)
                                }
                            }

                            HStack(spacing: 8) {
                                Button {
                                    UIPasteboard.general.string = ts.authUrl
                                    appState.bannerNotice = "已复制认证链接"
                                } label: {
                                    Text("复制链接")
                                        .font(.caption.weight(.semibold))
                                        .frame(maxWidth: .infinity)
                                        .padding(.vertical, 8)
                                        .background(IOSTheme.subtleFill, in: RoundedRectangle(cornerRadius: 8))
                                }
                                Button {
                                    Task {
                                        requestingLogin = true
                                        if let url = await appState.requestTailscaleLoginURL() {
                                            openURL(url)
                                        }
                                        requestingLogin = false
                                    }
                                } label: {
                                    Text(requestingLogin || ts.loginState == "fetching" ? "刷新中…" : "刷新链接")
                                        .font(.caption.weight(.semibold))
                                        .frame(maxWidth: .infinity)
                                        .padding(.vertical, 8)
                                        .background(IOSTheme.subtleFill, in: RoundedRectangle(cornerRadius: 8))
                                }
                                .disabled(requestingLogin || ts.loginState == "fetching")
                            }
                        }
                    } else if ts.state == "needs_approval" {
                        Text("设备已提交认证请求，请在 Headscale / Tailscale 管理后台批准后自动上线。")
                            .font(.caption)
                            .foregroundStyle(IOSTheme.orange)
                    } else if isConnectedState {
                        HStack(spacing: 10) {
                            if !ts.tailscaleIp.isEmpty {
                                Button {
                                    UIPasteboard.general.string = ts.tailscaleIp
                                    appState.bannerNotice = "已复制本机 IP: \(ts.tailscaleIp)"
                                } label: {
                                    Text("复制本机 IP")
                                        .font(.caption.weight(.semibold))
                                        .padding(.horizontal, 12)
                                        .padding(.vertical, 8)
                                        .background(IOSTheme.subtleFill, in: RoundedRectangle(cornerRadius: 8))
                                }
                            }
                            Button("退出登录") {
                                Task { await appState.logoutTailscale() }
                            }
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(IOSTheme.red)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 8)
                            .background(IOSTheme.red.opacity(0.12), in: RoundedRectangle(cornerRadius: 8))
                        }
                    } else if ts.state == "needs_login" || !isConnectedState {
                        Button {
                            Task {
                                requestingLogin = true
                                if let url = await appState.requestTailscaleLoginURL() {
                                    openURL(url)
                                }
                                requestingLogin = false
                            }
                        } label: {
                            Text(requestingLogin || ts.loginState == "fetching" ? "正在获取认证链接…" : "获取认证链接")
                                .font(.subheadline.weight(.semibold))
                                .frame(maxWidth: .infinity)
                                .padding(.vertical, 10)
                                .background(IOSTheme.accent, in: RoundedRectangle(cornerRadius: 10))
                                .foregroundStyle(.white)
                        }
                        .disabled(requestingLogin || ts.loginState == "fetching")
                    }

                    let errorText = !ts.loginError.isEmpty ? ts.loginError : (ts.state == "error" ? ts.message : "")
                    if !errorText.isEmpty {
                        Text(errorText)
                            .font(.caption)
                            .foregroundStyle(IOSTheme.red)
                    }
                }
            }
        }
    }

    private var configCard: some View {
        let upstreamOpts = TailscaleUpstreamOptions.build(proxies: appState.proxies, current: defaultUpstream)
        return IOSCard(padding: 14) {
            VStack(alignment: .leading, spacing: 10) {
                Text("节点与自建服务器设置（Headscale / Tailscale）")
                    .font(.subheadline.weight(.semibold))

                VStack(alignment: .leading, spacing: 4) {
                    Text("节点名称 (Hostname)").font(.caption2).foregroundStyle(.secondary)
                    TextField("例如：my-iphone", text: $hostname)
                        .textFieldStyle(.roundedBorder)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }

                VStack(alignment: .leading, spacing: 4) {
                    Text("控制面地址（留空使用官方 Tailscale）").font(.caption2).foregroundStyle(.secondary)
                    TextField("https://headscale.example.com", text: $controlUrl)
                        .textFieldStyle(.roundedBorder)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }

                VStack(alignment: .leading, spacing: 4) {
                    Text(appState.status.settings.tailscale.authKeyConfigured ? "Pre-Auth Key（已保存，留空保持）" : "Pre-Auth Key（可选，留空走浏览器登录）")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                    SecureField("tskey-auth-...", text: $authKey)
                        .textFieldStyle(.roundedBorder)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }

                HStack {
                    Text("上游代理")
                        .font(.subheadline)
                    Spacer()
                    Picker("上游代理", selection: $defaultUpstream) {
                        ForEach(upstreamOpts, id: \.value) { opt in
                            Text(opt.label).tag(opt.value)
                        }
                    }
                    .pickerStyle(.menu)
                    .labelsHidden()
                }

                Toggle("接收子网路由 (Accept Routes)", isOn: $acceptRoutes)
                    .font(.subheadline)
                    .tint(IOSTheme.accent)
                Toggle("启用 MagicDNS", isOn: $acceptDns)
                    .font(.subheadline)
                    .tint(IOSTheme.accent)

                Button {
                    Task { await saveConfig() }
                } label: {
                    Text(saving ? "保存中…" : "保存并应用")
                        .font(.subheadline.weight(.semibold))
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 11)
                        .background(IOSTheme.accent, in: RoundedRectangle(cornerRadius: 10))
                        .foregroundStyle(.white)
                }
                .disabled(saving)
            }
        }
    }

    private var peersCard: some View {
        IOSCard(padding: 14) {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Text("Tailnet 设备")
                        .font(.subheadline.weight(.semibold))
                    Spacer()
                    Text("\(ts.onlineCount) 在线 · \(ts.peers.count) 总计")
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(.secondary)
                }

                ForEach(ts.peers) { peer in
                    HStack(spacing: 10) {
                        VStack(alignment: .leading, spacing: 2) {
                            HStack(spacing: 6) {
                                Text(peer.name)
                                    .font(.subheadline.weight(.semibold))
                                StatusPill(text: peer.online ? "在线" : "离线", tint: peer.online ? IOSTheme.green : .secondary)
                            }
                            let ip = peer.primaryIPv4 ?? peer.addrs.first ?? ""
                            Text([ip, peer.dnsName].filter { !$0.isEmpty }.joined(separator: " · "))
                                .font(.caption2.monospaced())
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                            if let ping = pingResults[peer.id] {
                                Text(ping)
                                    .font(.caption2.monospacedDigit())
                                    .foregroundStyle(IOSTheme.accent)
                            }
                        }
                        Spacer()
                        HStack(spacing: 6) {
                            if peer.exitOption {
                                let ip = peer.primaryIPv4 ?? peer.addrs.first ?? ""
                                let activeExit = peer.isExitNode || ts.exitNode == peer.id || (!ip.isEmpty && ts.exitNode == ip)
                                Button(activeExit ? "取消出口" : "设为出口") {
                                    let target = activeExit ? "" : (peer.id.isEmpty ? ip : peer.id)
                                    Task { await appState.setTailscaleExitNode(target) }
                                }
                                .font(.caption.weight(.semibold))
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .background(IOSTheme.subtleFill, in: RoundedRectangle(cornerRadius: 8))
                            }
                            if peer.online, let addr = peer.primaryIPv4 ?? peer.addrs.first, !addr.isEmpty {
                                Button("Ping") {
                                    Task {
                                        pingResults[peer.id] = "测速中…"
                                        pingResults[peer.id] = await appState.pingPeer(addr)
                                    }
                                }
                                .font(.caption.weight(.semibold))
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .background(IOSTheme.subtleFill, in: RoundedRectangle(cornerRadius: 8))
                            }
                        }
                    }
                    .padding(.vertical, 4)
                    if peer.id != ts.peers.last?.id {
                        Divider()
                    }
                }
            }
        }
    }

    private var stateBadgeTint: Color {
        if !ts.enabled { return .secondary }
        switch ts.state {
        case "connected": return IOSTheme.green
        case "needs_login", "needs_approval", "starting", "connecting": return IOSTheme.orange
        case "error": return IOSTheme.red
        default: return .secondary
        }
    }

    private var stateBadgeText: String {
        if !ts.enabled { return "未启用" }
        switch ts.state {
        case "connected": return "已连接"
        case "needs_login": return "等待认证"
        case "needs_approval": return "等待审批"
        case "starting", "connecting": return "连接中"
        case "error": return "连接异常"
        default: return "待连接"
        }
    }

    private func saveConfig(overrideEnabled: Bool? = nil) async {
        saving = true
        defer { saving = false }
        let cur = appState.status.settings.tailscale
        let trimmedKey = authKey.trimmingCharacters(in: .whitespacesAndNewlines)
        let req = TailscaleUpdateRequest(
            enabled: overrideEnabled ?? enabled,
            hostname: hostname.trimmingCharacters(in: .whitespacesAndNewlines),
            authKey: trimmedKey.isEmpty ? nil : trimmedKey,
            clearAuthKey: false,
            controlUrl: controlUrl.trimmingCharacters(in: .whitespacesAndNewlines),
            exitNode: cur.exitNode,
            exitNodeAllowLan: cur.exitNodeAllowLan,
            acceptRoutes: acceptRoutes,
            acceptDns: acceptDns,
            ephemeral: cur.ephemeral,
            defaultUpstream: TailscaleUpstreamOptions.normalize(defaultUpstream),
            extraRoutes: cur.extraRoutes
        )
        await appState.saveTailscale(req)
        authKey = ""
    }
}
