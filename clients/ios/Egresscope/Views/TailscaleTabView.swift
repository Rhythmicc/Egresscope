import SwiftUI

struct TailscaleTabView: View {
    @EnvironmentObject private var appState: IOSAppState
    @Environment(\.openURL) private var openURL

    @State private var enabled = false
    @State private var hostname = ""
    @State private var controlUrl = ""
    @State private var authKey = ""
    @State private var acceptRoutes = true
    @State private var acceptDns = true
    @State private var loadedConfig = false
    @State private var saving = false
    @State private var requestingLogin = false
    @State private var pingResults: [String: String] = [:]

    private var ts: TailscaleRuntime { appState.status.tailscale }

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
            .onAppear { syncFromSettings() }
            .onChange(of: appState.status.settings.tailscale) { _ in
                if !loadedConfig { syncFromSettings() }
            }
        }
    }

    private func syncFromSettings() {
        let cfg = appState.status.settings.tailscale
        enabled = cfg.enabled
        hostname = cfg.hostname
        controlUrl = cfg.controlUrl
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
                                tint: ts.state == "Running" ? IOSTheme.green : (ts.enabled ? IOSTheme.orange : .secondary)
                            )
                        }
                        Text("单 VPN 隧道同时承载代理分流与 Tailscale / Headscale 私有内网")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Toggle("", isOn: $enabled)
                        .labelsHidden()
                        .tint(IOSTheme.accent)
                        .onChange(of: enabled) { _ in
                            Task { await saveConfig() }
                        }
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

                    HStack(spacing: 10) {
                        if ts.state != "Running" {
                            Button {
                                Task {
                                    requestingLogin = true
                                    if let url = await appState.requestTailscaleLoginURL() {
                                        openURL(url)
                                    }
                                    requestingLogin = false
                                }
                            } label: {
                                Text(requestingLogin ? "正在获取认证链接…" : "获取认证链接")
                                    .font(.subheadline.weight(.semibold))
                                    .frame(maxWidth: .infinity)
                                    .padding(.vertical, 10)
                                    .background(IOSTheme.accent, in: RoundedRectangle(cornerRadius: 10))
                                    .foregroundStyle(.white)
                            }
                            .disabled(requestingLogin)
                        } else {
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
                            Button("退出登录") {
                                Task { await appState.logoutTailscale() }
                            }
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(IOSTheme.red)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 8)
                            .background(IOSTheme.red.opacity(0.12), in: RoundedRectangle(cornerRadius: 8))
                        }
                    }
                }
            }
        }
    }

    private var configCard: some View {
        IOSCard(padding: 14) {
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
                    Text("Pre-Auth Key（可选，留空走浏览器登录）").font(.caption2).foregroundStyle(.secondary)
                    SecureField("tskey-auth-...", text: $authKey)
                        .textFieldStyle(.roundedBorder)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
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
                        if let addr = peer.primaryIPv4 ?? peer.addrs.first, !addr.isEmpty {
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
                    .padding(.vertical, 4)
                    if peer.id != ts.peers.last?.id {
                        Divider()
                    }
                }
            }
        }
    }

    private var stateBadgeText: String {
        if !ts.enabled { return "未启用" }
        switch ts.state {
        case "Running": return "已连接"
        case "NeedsLogin": return "等待认证"
        case "Starting": return "启动中"
        default: return ts.state.isEmpty ? "待连接" : ts.state
        }
    }

    private func saveConfig() async {
        saving = true
        defer { saving = false }
        let cur = appState.status.settings.tailscale
        let trimmedKey = authKey.trimmingCharacters(in: .whitespacesAndNewlines)
        let req = TailscaleUpdateRequest(
            enabled: enabled,
            hostname: hostname.trimmingCharacters(in: .whitespacesAndNewlines),
            authKey: trimmedKey.isEmpty ? nil : trimmedKey,
            clearAuthKey: false,
            controlUrl: controlUrl.trimmingCharacters(in: .whitespacesAndNewlines),
            exitNode: cur.exitNode,
            exitNodeAllowLan: cur.exitNodeAllowLan,
            acceptRoutes: acceptRoutes,
            acceptDns: acceptDns,
            ephemeral: cur.ephemeral,
            defaultUpstream: cur.defaultUpstream,
            extraRoutes: cur.extraRoutes
        )
        await appState.saveTailscale(req)
        authKey = ""
    }
}
