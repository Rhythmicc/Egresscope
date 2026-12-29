import SwiftUI

struct ConnectionsView: View {
    @EnvironmentObject private var appState: AppState
    @State private var filterText: String = ""
    @State private var customRuleDraft: CustomRuleDraft?

    var body: some View {
        let rows = filteredConnections
        VStack(spacing: 12) {
            VStack(spacing: 12) {
                ConnectionsMetricsGrid()
                toolbar
            }
            .padding(.top, 4)
            .frame(maxWidth: EgressTheme.contentWidth)
            .padding(.horizontal, EgressTheme.inset)
            .frame(maxWidth: .infinity)

            if !appState.status.running {
                WorkspaceEmptyState(
                    title: "核心已停止",
                    symbol: "network.slash"
                ) {
                    Button("启动核心") { Task { await appState.toggleCoreRunning() } }
                        .primaryGlassButton()
                        .controlSize(.large)
                        .disabled(!appState.connected)
                }
            } else if rows.isEmpty {
                WorkspaceEmptyState(
                    title: filterText.isEmpty ? "暂无连接" : "无匹配连接",
                    symbol: filterText.isEmpty ? "checkmark.circle" : "magnifyingglass"
                ) {
                    if !filterText.isEmpty {
                        Button("清除筛选") { filterText = "" }
                            .secondaryGlassButton()
                    }
                }
            } else {
                ScrollView {
                    WorkspaceCard(inset: 0) {
                        LazyVStack(spacing: 0) {
                            let lastId = rows.last?.id
                            ForEach(rows) { conn in
                                ConnectionRowView(
                                    conn: conn,
                                    onQuickRule: { content, note in
                                        Task { await appState.addQuickCustomRule(content: content, note: note) }
                                    },
                                    onCustomRule: { draft in
                                        customRuleDraft = draft
                                    },
                                    onClose: {
                                        Task { await appState.closeConnection(id: conn.id) }
                                    }
                                )
                                .equatable()
                                if conn.id != lastId {
                                    Rectangle()
                                        .fill(EgressTheme.divider)
                                        .frame(height: 1)
                                        .padding(.leading, 16)
                                }
                            }
                        }
                    }
                    .frame(maxWidth: EgressTheme.contentWidth)
                    .padding(.horizontal, EgressTheme.inset)
                    .padding(.bottom, EgressTheme.inset)
                    .frame(maxWidth: .infinity)
                }
                .egressScrollEdgeEffect()
            }
        }
        .sheet(item: $customRuleDraft) { draft in
            CustomRuleEditorSheet(draft: draft)
                .environmentObject(appState)
        }
        .onAppear {
            applyConnectionFilterSeed()
        }
        .onChange(of: appState.connectionFilterSeed) { _, _ in
            applyConnectionFilterSeed()
        }
    }

    private func applyConnectionFilterSeed() {
        let seed = appState.connectionFilterSeed.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !seed.isEmpty else { return }
        filterText = seed
        appState.connectionFilterSeed = ""
    }

    private var toolbar: some View {
        HStack(spacing: 10) {
            SearchFieldPill(placeholder: "筛选域名 / 来源 IP / 进程 / 节点 / 规则", text: $filterText)
                .frame(maxWidth: 340)

            Spacer(minLength: 8)

            GlassCluster(spacing: 8) {
                Button {
                    Task { await appState.refreshConnections(userInitiated: true) }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .secondaryGlassButton()

                Button {
                    Task { await appState.closeAllConnections() }
                } label: {
                    Label("全部断开", systemImage: "xmark.circle")
                }
                .secondaryGlassButton(destructive: true)
                .disabled(appState.connections.connections.isEmpty)
            }
        }
    }

    private var filteredConnections: [ProxyConnection] {
        let q = filterText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !q.isEmpty else { return appState.connections.connections }
        return appState.connections.connections.filter { conn in
            conn.metadata.displayHost.localizedCaseInsensitiveContains(q)
            || conn.metadata.sourceIP.localizedCaseInsensitiveContains(q)
            || conn.metadata.displayProcess.localizedCaseInsensitiveContains(q)
            || conn.chains.contains(where: { $0.localizedCaseInsensitiveContains(q) })
            || conn.rule.localizedCaseInsensitiveContains(q)
        }
    }
}

private struct ConnectionsMetricsGrid: View {
    @EnvironmentObject private var telemetry: TelemetryStore

    var body: some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 14) {
                tile(0).frame(minWidth: 165)
                tile(1).frame(minWidth: 165)
                tile(2).frame(minWidth: 165)
                tile(3).frame(minWidth: 165)
            }
            VStack(spacing: 12) {
                HStack(spacing: 12) {
                    tile(0)
                    tile(1)
                }
                HStack(spacing: 12) {
                    tile(2)
                    tile(3)
                }
            }
        }
    }

    @ViewBuilder
    private func tile(_ index: Int) -> some View {
        switch index {
        case 0:
            MetricTile(
                title: "活跃连接",
                value: "\(telemetry.activeConnections)",
                symbol: "arrow.left.arrow.right.circle",
                tone: EgressTheme.accent
            )
        case 1:
            MetricTile(
                title: "累计上传",
                value: ByteFormat.bytes(telemetry.uploadTotal),
                symbol: "arrow.up.circle",
                tone: EgressTheme.teal
            )
        case 2:
            MetricTile(
                title: "累计下载",
                value: ByteFormat.bytes(telemetry.downloadTotal),
                symbol: "arrow.down.circle",
                tone: .green
            )
        default:
            MetricTile(
                title: "核心内存",
                value: ByteFormat.bytes(telemetry.memory),
                symbol: "memorychip",
                tone: .purple
            )
        }
    }
}

private struct ConnectionRowView: View, Equatable {
    let conn: ProxyConnection
    let onQuickRule: (String, String) -> Void
    let onCustomRule: (CustomRuleDraft) -> Void
    let onClose: () -> Void

    static func == (lhs: ConnectionRowView, rhs: ConnectionRowView) -> Bool {
        lhs.conn == rhs.conn
    }

    private var host: String {
        conn.metadata.host.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var destIP: String {
        conn.metadata.destinationIP.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var hasDomain: Bool {
        !host.isEmpty && !QuickRuleHelper.isIPAddress(host)
    }

    private var rootDomain: String {
        QuickRuleHelper.suggestedRootDomain(for: host)
    }

    private var ipTarget: String {
        if !host.isEmpty && QuickRuleHelper.isIPAddress(host) { return host }
        return destIP
    }

    private var processName: String {
        let p = conn.metadata.displayProcess.trimmingCharacters(in: .whitespacesAndNewlines)
        return (p.isEmpty || p == "-") ? "" : p
    }

    var body: some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(conn.metadata.destinationPort.isEmpty
                         ? conn.metadata.displayHost
                         : "\(conn.metadata.displayHost):\(conn.metadata.destinationPort)")
                        .font(.system(size: 14.5, weight: .medium))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                    Text(conn.metadata.network.uppercased())
                        .font(.caption2.weight(.semibold).monospaced())
                        .foregroundStyle(EgressTheme.accentText)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 1)
                        .background(EgressTheme.accentSoft, in: Capsule())
                }

                HStack(spacing: 10) {
                    Label(conn.metadata.displayProcess, systemImage: "macwindow")
                        .font(.system(size: 12.5))
                        .foregroundStyle(EgressTheme.secondaryText)
                    if !conn.rule.isEmpty {
                        Text("\(conn.rule)\(conn.rulePayload.isEmpty ? "" : " · \(conn.rulePayload)")")
                            .font(.system(size: 12.5))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(1)
                    }
                }
            }

            Spacer(minLength: 8)

            VStack(alignment: .trailing, spacing: 4) {
                Text(conn.chains.reversed().joined(separator: " → "))
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(EgressTheme.teal)
                    .lineLimit(1)
                Text("↑ \(ByteFormat.bytes(conn.upload))   ↓ \(ByteFormat.bytes(conn.download))")
                    .font(.system(size: 12).monospacedDigit())
                    .foregroundStyle(EgressTheme.secondaryText)
            }

            Menu {
                quickRuleMenuItems
            } label: {
                Image(systemName: "plus.circle")
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                    .frame(width: 24, height: 24)
                    .contentShape(Circle())
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .fixedSize()
            .egressHover(cornerRadius: 12)
            .help("为此连接快速添加规则")

            Button(action: onClose) {
                Image(systemName: "xmark.circle.fill")
                    .font(.system(size: 14))
                    .foregroundStyle(EgressTheme.secondaryText)
                    .frame(width: 24, height: 24)
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .egressHover(cornerRadius: 12)
            .help("断开此连接")
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
        .egressHover(cornerRadius: 8)
        .contextMenu {
            quickRuleMenuItems
            Divider()
            Button(role: .destructive, action: onClose) {
                Label("断开连接", systemImage: "xmark.circle")
            }
        }
    }

    @ViewBuilder
    private var quickRuleMenuItems: some View {
        if hasDomain {
            Section("域名 · \(rootDomain)") {
                Button("域名直连 (\(rootDomain))") {
                    onQuickRule("DOMAIN-SUFFIX,\(rootDomain),🎯 全球直连", "连接快捷规则")
                }
                Button("域名走代理 (\(rootDomain))") {
                    onQuickRule("DOMAIN-SUFFIX,\(rootDomain),🚀 节点选择", "连接快捷规则")
                }
                Button("域名拦截 (\(rootDomain))") {
                    onQuickRule("DOMAIN-SUFFIX,\(rootDomain),🛑 全球拦截", "连接快捷规则")
                }
                Button("精确域名 / 自定义策略…") {
                    onCustomRule(CustomRuleDraft(content: "DOMAIN,\(host),🎯 全球直连", placement: "before", note: ""))
                }
            }
        }
        if !processName.isEmpty {
            Section("进程 · \(processName)") {
                Button("进程直连 (\(processName))") {
                    onQuickRule("PROCESS-NAME,\(processName),🎯 全球直连", "进程快捷规则")
                }
                Button("进程走代理 (\(processName))") {
                    onQuickRule("PROCESS-NAME,\(processName),🚀 节点选择", "进程快捷规则")
                }
                Button("进程拦截 (\(processName))") {
                    onQuickRule("PROCESS-NAME,\(processName),🛑 全球拦截", "进程快捷规则")
                }
            }
        }
        if !ipTarget.isEmpty {
            let ipType = ipTarget.contains(":") ? "IP-CIDR6" : "IP-CIDR"
            let cidr = ipTarget.contains(":") ? "\(ipTarget)/128" : "\(ipTarget)/32"
            Section("IP · \(ipTarget)") {
                Button("IP 直连 (\(ipTarget))") {
                    onQuickRule("\(ipType),\(cidr),🎯 全球直连,no-resolve", "IP 快捷规则")
                }
                Button("IP 走代理 (\(ipTarget))") {
                    onQuickRule("\(ipType),\(cidr),🚀 节点选择,no-resolve", "IP 快捷规则")
                }
                Button("IP 拦截 (\(ipTarget))") {
                    onQuickRule("\(ipType),\(cidr),🛑 全球拦截,no-resolve", "IP 快捷规则")
                }
            }
        }
    }
}
