import SwiftUI

struct ConnectionsView: View {
    @EnvironmentObject private var appState: AppState
    @AppStorage("egresscope.connectionsSortKey") private var sortKeyRaw: String = ConnectionSortKey.speed.rawValue
    @State private var sortDescending: Bool = true
    @State private var scopeFilter: ConnectionScopeFilter = .all
    @State private var filterText: String = ""
    @State private var customRuleDraft: CustomRuleDraft?

    private var sortKey: ConnectionSortKey {
        ConnectionSortKey(rawValue: sortKeyRaw) ?? .speed
    }

    private var sortKeyBinding: Binding<ConnectionSortKey> {
        Binding(
            get: { sortKey },
            set: { next in
                if sortKey != next {
                    sortKeyRaw = next.rawValue
                    sortDescending = next.defaultDescending
                }
            }
        )
    }

    var body: some View {
        let allConnections = appState.connections.connections
        let rates = appState.connectionRates
        let ruleSetNames = buildRuleSetNameMap()
        let lanDeviceNames = buildLANDeviceNameMap()
        let rows = filteredAndSortedConnections(
            allConnections: allConnections,
            rates: rates,
            ruleSetNames: ruleSetNames,
            lanDeviceNames: lanDeviceNames
        )

        VStack(spacing: 10) {
            VStack(spacing: 10) {
                ConnectionsVisualOverviewCard(
                    connections: allConnections,
                    rates: rates,
                    activeFilter: filterText,
                    onSelectNodeFilter: { query in
                        if filterText == query {
                            filterText = ""
                        } else {
                            filterText = query
                        }
                    }
                )
                toolbar
            }
            .padding(.top, 2)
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
                    title: (filterText.isEmpty && scopeFilter == .all) ? "暂无连接" : "无匹配连接",
                    symbol: (filterText.isEmpty && scopeFilter == .all) ? "checkmark.circle" : "magnifyingglass"
                ) {
                    if !filterText.isEmpty || scopeFilter != .all {
                        Button("清除筛选") {
                            filterText = ""
                            scopeFilter = .all
                        }
                        .secondaryGlassButton()
                    }
                }
            } else {
                ScrollView {
                    WorkspaceCard(inset: 0, radius: 16) {
                        VStack(spacing: 0) {
                            tableHeaderRow
                            Rectangle()
                                .fill(EgressTheme.divider)
                                .frame(height: 1)

                            LazyVStack(spacing: 0) {
                                let lastId = rows.last?.id
                                let now = Date()
                                ForEach(rows) { conn in
                                    let rate = rates[conn.id] ?? .zero
                                    ConnectionRowView(
                                        conn: conn,
                                        rate: rate,
                                        friendlyRule: formatFriendlyRule(conn: conn, ruleSetNames: ruleSetNames),
                                        sourceLabel: formatSourceLabel(conn: conn, lanDeviceNames: lanDeviceNames),
                                        ageText: EgressFormat.connectionAge(startISO: conn.start, now: now),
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
                                            .padding(.leading, 14)
                                    }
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
            sortDescending = sortKey.defaultDescending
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

    private func toggleHeaderSort(_ target: ConnectionSortKey) {
        if sortKey == target {
            sortDescending.toggle()
        } else {
            sortKeyRaw = target.rawValue
            sortDescending = target.defaultDescending
        }
    }

    private var toolbar: some View {
        HStack(spacing: 8) {
            SearchFieldPill(placeholder: "筛选域名 / IP / 进程 / 节点 / 规则", text: $filterText)
                .frame(minWidth: 170, maxWidth: 256)

            EgressSegmentedControl(
                title: "连接范围",
                selection: $scopeFilter,
                options: ConnectionScopeFilter.allCases.map {
                    EgressPickerOption($0.title, value: $0)
                }
            )
            .controlSize(.small)
            .frame(width: 224)

            Spacer(minLength: 4)

            HStack(spacing: 6) {
                EgressMenuPicker(
                    title: "排序方式",
                    selection: sortKeyBinding,
                    options: ConnectionSortKey.allCases.map {
                        EgressPickerOption($0.title, value: $0)
                    }
                )
                .frame(width: 112)

                Button {
                    sortDescending.toggle()
                } label: {
                    Image(systemName: sortDescending ? "arrow.down" : "arrow.up")
                        .font(.system(size: 11.5, weight: .semibold))
                        .frame(width: 14, height: 14)
                }
                .secondaryGlassButton()
                .controlSize(.small)
                .help(sortDescending ? "当前降序，点击切换升序" : "当前升序，点击切换降序")
            }

            GlassCluster(spacing: 6) {
                Button {
                    Task { await appState.refreshConnections(userInitiated: true) }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .secondaryGlassButton()
                .controlSize(.small)

                Button {
                    Task { await appState.closeAllConnections() }
                } label: {
                    Label("全部断开", systemImage: "xmark.circle")
                }
                .secondaryGlassButton(destructive: true)
                .controlSize(.small)
                .disabled(appState.connections.connections.isEmpty)
            }
        }
    }

    private var tableHeaderRow: some View {
        HStack(spacing: 10) {
            sortableColumnHeader("目标 / 规则", key: .host, alignment: .leading)
                .frame(maxWidth: .infinity, alignment: .leading)

            Text("出站策略 → 落地节点")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(EgressTheme.tertiaryText)
                .frame(width: ConnectionTableColumns.routeWidth, alignment: .leading)

            sortableColumnHeader("实时速率", key: .speed, alignment: .trailing)
                .frame(width: ConnectionTableColumns.rateWidth, alignment: .trailing)

            sortableColumnHeader("累计流量", key: .totalTraffic, alignment: .trailing)
                .frame(width: ConnectionTableColumns.totalWidth, alignment: .trailing)

            sortableColumnHeader("时长", key: .time, alignment: .trailing)
                .frame(width: ConnectionTableColumns.ageWidth, alignment: .trailing)

            Text("")
                .frame(width: ConnectionTableColumns.actionsWidth)
        }
        .padding(.horizontal, 14)
        .frame(height: 30)
        .background(EgressTheme.bentoInsetSurface)
    }

    private func sortableColumnHeader(_ title: String, key: ConnectionSortKey, alignment: Alignment) -> some View {
        let isActive = sortKey == key
        return Button {
            toggleHeaderSort(key)
        } label: {
            HStack(spacing: 3) {
                if alignment == .trailing, isActive {
                    Image(systemName: sortDescending ? "chevron.down" : "chevron.up")
                        .font(.system(size: 9, weight: .bold))
                        .foregroundStyle(EgressTheme.accentText)
                }
                Text(title)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(isActive ? EgressTheme.primaryText : EgressTheme.tertiaryText)
                if alignment == .leading, isActive {
                    Image(systemName: sortDescending ? "chevron.down" : "chevron.up")
                        .font(.system(size: 9, weight: .bold))
                        .foregroundStyle(EgressTheme.accentText)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private func buildRuleSetNameMap() -> [String: String] {
        var map: [String: String] = [:]
        map.reserveCapacity(appState.rulesWorkspace.ruleSets.count * 2)
        for rs in appState.rulesWorkspace.ruleSets {
            let trimmedName = rs.name.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmedName.isEmpty else { continue }
            if !rs.providerId.isEmpty {
                map[rs.providerId] = trimmedName
            }
            if !rs.id.isEmpty {
                map[rs.id] = trimmedName
            }
        }
        return map
    }

    private func buildLANDeviceNameMap() -> [String: String] {
        var map: [String: String] = [:]
        for dev in appState.gatewayDevices.devices {
            let ip = dev.ip.trimmingCharacters(in: .whitespacesAndNewlines)
            let name = dev.name.trimmingCharacters(in: .whitespacesAndNewlines)
            if !ip.isEmpty, !name.isEmpty, name != ip {
                map[ip] = name
            }
        }
        return map
    }

    private func formatFriendlyRule(conn: ProxyConnection, ruleSetNames: [String: String]) -> String {
        let rawRule = conn.rule.trimmingCharacters(in: .whitespacesAndNewlines)
        let rawPayload = conn.rulePayload.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !rawRule.isEmpty else { return "" }

        let upper = rawRule.uppercased()
        if upper == "RULESET" || upper == "RULE-SET" {
            if let friendly = ruleSetNames[rawPayload] {
                return "规则集 · \(friendly)"
            }
            if rawPayload.isEmpty { return "规则集" }
            return "规则集 · \(rawPayload)"
        }
        if upper == "MATCH" {
            return "兜底匹配"
        }
        if rawPayload.isEmpty {
            return rawRule
        }
        return "\(rawRule) · \(rawPayload)"
    }

    private func formatSourceLabel(conn: ProxyConnection, lanDeviceNames: [String: String]) -> String {
        let proc = conn.metadata.displayProcess.trimmingCharacters(in: .whitespacesAndNewlines)
        if !proc.isEmpty && proc != "-" {
            return proc
        }
        let srcIP = conn.metadata.sourceIP.trimmingCharacters(in: .whitespacesAndNewlines)
        if !srcIP.isEmpty && srcIP != "127.0.0.1" && srcIP != "::1" && srcIP != "198.18.0.1" {
            return lanDeviceNames[srcIP] ?? srcIP
        }
        let inboundType = conn.metadata.type.trimmingCharacters(in: .whitespacesAndNewlines)
        if !inboundType.isEmpty {
            return inboundType.uppercased()
        }
        return ""
    }

    private func filteredAndSortedConnections(
        allConnections: [ProxyConnection],
        rates: [String: ConnectionRateSample],
        ruleSetNames: [String: String],
        lanDeviceNames: [String: String]
    ) -> [ProxyConnection] {
        let q = filterText.trimmingCharacters(in: .whitespacesAndNewlines)

        let filtered = allConnections.filter { conn in
            switch scopeFilter {
            case .all:
                break
            case .active:
                if (rates[conn.id]?.totalBytesPerSec ?? 0) <= 0 {
                    return false
                }
            case .proxy:
                if conn.isDirect || conn.isReject {
                    return false
                }
            case .direct:
                if !conn.isDirect {
                    return false
                }
            }

            guard !q.isEmpty else { return true }
            if conn.metadata.displayHost.localizedCaseInsensitiveContains(q)
                || conn.metadata.sourceIP.localizedCaseInsensitiveContains(q)
                || conn.metadata.displayProcess.localizedCaseInsensitiveContains(q)
                || conn.chains.contains(where: { $0.localizedCaseInsensitiveContains(q) })
                || conn.rule.localizedCaseInsensitiveContains(q)
                || conn.rulePayload.localizedCaseInsensitiveContains(q) {
                return true
            }
            if let friendly = ruleSetNames[conn.rulePayload], friendly.localizedCaseInsensitiveContains(q) {
                return true
            }
            if let devName = lanDeviceNames[conn.metadata.sourceIP], devName.localizedCaseInsensitiveContains(q) {
                return true
            }
            return false
        }

        return ConnectionRateTracker.sortConnections(
            filtered,
            rates: rates,
            key: sortKey,
            descending: sortDescending
        )
    }
}

private enum ConnectionTableColumns {
    static let routeWidth: CGFloat = 212
    static let rateWidth: CGFloat = 102
    static let totalWidth: CGFloat = 92
    static let ageWidth: CGFloat = 40
    static let actionsWidth: CGFloat = 50
}

// MARK: - Compact Visual Overview Header (~80pt)

private struct ConnectionsVisualOverviewCard: View {
    @EnvironmentObject private var telemetry: TelemetryStore
    let connections: [ProxyConnection]
    let rates: [String: ConnectionRateSample]
    let activeFilter: String
    let onSelectNodeFilter: (String) -> Void

    private struct OutboundBarItem: Identifiable {
        let id: String
        let label: String
        let filterQuery: String
        let value: Int64
        let isDirect: Bool
        let isReject: Bool
    }

    private var stats: (
        total: Int,
        activeTransfer: Int,
        tcp: Int,
        udp: Int,
        proxy: Int,
        direct: Int,
        reject: Int,
        topOutbounds: [OutboundBarItem],
        rankedByRate: Bool
    ) {
        let total = connections.count
        var activeTransfer = 0
        var tcp = 0
        var udp = 0
        var proxy = 0
        var direct = 0
        var reject = 0

        var rateByNode: [String: Int64] = [:]
        var bytesByNode: [String: Int64] = [:]
        var labelByNode: [String: String] = [:]
        var queryByNode: [String: String] = [:]
        var totalLiveRate: Int64 = 0

        for conn in connections {
            let rate = rates[conn.id]?.totalBytesPerSec ?? 0
            if rate > 0 { activeTransfer += 1 }
            totalLiveRate += rate

            if conn.metadata.network.lowercased() == "udp" {
                udp += 1
            } else {
                tcp += 1
            }

            if conn.isReject {
                reject += 1
            } else if conn.isDirect {
                direct += 1
            } else {
                proxy += 1
            }

            let rawLeaf = conn.leafOutbound.isEmpty ? "DIRECT" : conn.leafOutbound
            let key: String
            let label: String
            let query: String
            if conn.isDirect {
                key = "DIRECT"
                label = "🎯 直连"
                query = "DIRECT"
            } else if conn.isReject {
                key = "REJECT"
                label = "🛑 拦截"
                query = "REJECT"
            } else {
                key = rawLeaf
                label = rawLeaf
                query = rawLeaf
            }
            labelByNode[key] = label
            queryByNode[key] = query
            rateByNode[key, default: 0] += rate
            bytesByNode[key, default: 0] += max(0, conn.download + conn.upload)
        }

        let useRate = totalLiveRate > 0
        let sourceMap = useRate ? rateByNode : bytesByNode
        let sortedKeys = sourceMap.keys.sorted { a, b in
            let va = sourceMap[a] ?? 0
            let vb = sourceMap[b] ?? 0
            if va != vb { return va > vb }
            let ba = bytesByNode[a] ?? 0
            let bb = bytesByNode[b] ?? 0
            if ba != bb { return ba > bb }
            return a < b
        }

        let topItems: [OutboundBarItem] = sortedKeys.prefix(3).map { key in
            let val = sourceMap[key] ?? 0
            return OutboundBarItem(
                id: key,
                label: labelByNode[key] ?? key,
                filterQuery: queryByNode[key] ?? key,
                value: val,
                isDirect: key == "DIRECT",
                isReject: key == "REJECT"
            )
        }

        return (total, activeTransfer, tcp, udp, proxy, direct, reject, topItems, useRate)
    }

    private static let panelHeight: CGFloat = 64

    private var downValues: [Double] {
        let hist = telemetry.trafficHistory
        if hist.count >= 2 { return hist.suffix(40).map { Double($0.down) } }
        return [0, Double(telemetry.traffic.down), 0]
    }

    private var upValues: [Double] {
        let hist = telemetry.trafficHistory
        if hist.count >= 2 { return hist.suffix(40).map { Double($0.up) } }
        return [0, Double(telemetry.traffic.up), 0]
    }

    private var yMax: Double {
        max(1024.0, (downValues.max() ?? 0) * 1.18, (upValues.max() ?? 0) * 1.18, Double(max(telemetry.traffic.down, telemetry.traffic.up)) * 1.18)
    }

    var body: some View {
        let s = stats
        let displayTotal = max(s.total, telemetry.activeConnections)

        WorkspaceCard(inset: 12, radius: 16) {
            HStack(alignment: .top, spacing: 14) {
                // Panel 1: Live Throughput Sparkline + Cumulative Totals
                VStack(alignment: .leading, spacing: 4) {
                    HStack(alignment: .top, spacing: 8) {
                        VStack(alignment: .leading, spacing: 1) {
                            HStack(spacing: 3.5) {
                                Image(systemName: "arrow.down")
                                    .font(.system(size: 10, weight: .bold))
                                    .foregroundStyle(EgressTheme.accentText)
                                Text(MenuBarSpeedFormatter.format(telemetry.traffic.down))
                                    .font(.system(size: 13.5, weight: .bold, design: .rounded).monospacedDigit())
                                    .foregroundStyle(EgressTheme.primaryText)
                                    .lineLimit(1)
                            }
                            Text("累计 \(ByteFormat.bytes(telemetry.downloadTotal))")
                                .font(.system(size: 10, weight: .medium).monospacedDigit())
                                .foregroundStyle(EgressTheme.tertiaryText)
                                .lineLimit(1)
                        }

                        Spacer(minLength: 4)

                        VStack(alignment: .trailing, spacing: 1) {
                            HStack(spacing: 3.5) {
                                Image(systemName: "arrow.up")
                                    .font(.system(size: 10, weight: .bold))
                                    .foregroundStyle(EgressTheme.teal)
                                Text(MenuBarSpeedFormatter.format(telemetry.traffic.up))
                                    .font(.system(size: 13.5, weight: .bold, design: .rounded).monospacedDigit())
                                    .foregroundStyle(EgressTheme.primaryText)
                                    .lineLimit(1)
                            }
                            Text("累计 \(ByteFormat.bytes(telemetry.uploadTotal))")
                                .font(.system(size: 10, weight: .medium).monospacedDigit())
                                .foregroundStyle(EgressTheme.tertiaryText)
                                .lineLimit(1)
                        }
                    }

                    Spacer(minLength: 0)

                    ConnectionsThroughputSparkline(
                        downValues: downValues,
                        upValues: upValues,
                        yMax: yMax
                    )
                    .frame(height: 26)
                    .allowsHitTesting(false)
                }
                .frame(maxWidth: .infinity, minHeight: Self.panelHeight, maxHeight: Self.panelHeight, alignment: .topLeading)

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(width: 1, height: Self.panelHeight)

                // Panel 2: Connection Split Distribution Bar (Proxy / Direct / Reject + TCP/UDP)
                VStack(alignment: .leading, spacing: 0) {
                    HStack(spacing: 6) {
                        Text("\(displayTotal)")
                            .font(.system(size: 16, weight: .bold, design: .rounded).monospacedDigit())
                            .foregroundStyle(EgressTheme.primaryText)
                        Text("活跃连接")
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(EgressTheme.secondaryText)
                        if s.activeTransfer > 0 {
                            Text("\(s.activeTransfer) 传输中")
                                .font(.system(size: 10, weight: .semibold).monospacedDigit())
                                .foregroundStyle(EgressTheme.accentText)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 1.5)
                                .background(EgressTheme.accentSoft, in: Capsule())
                        }
                        Spacer(minLength: 4)
                        Text("TCP \(s.tcp) · UDP \(s.udp)")
                            .font(.system(size: 10.5).monospacedDigit())
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                    .frame(height: 20)

                    Spacer(minLength: 0)

                    stackedSplitBar(proxy: s.proxy, direct: s.direct, reject: s.reject)
                        .frame(height: 7)

                    Spacer(minLength: 0)

                    HStack(spacing: 10) {
                        let denom = max(1, s.total)
                        legendDot(
                            color: EgressTheme.accent,
                            label: "代理 \(s.proxy)",
                            pct: Int((Double(s.proxy) / Double(denom) * 100).rounded())
                        )
                        legendDot(
                            color: EgressTheme.teal,
                            label: "直连 \(s.direct)",
                            pct: Int((Double(s.direct) / Double(denom) * 100).rounded())
                        )
                        if s.reject > 0 {
                            legendDot(
                                color: EgressTheme.destructive,
                                label: "拦截 \(s.reject)",
                                pct: nil
                            )
                        }
                        Spacer(minLength: 0)
                    }
                    .frame(height: 16)
                }
                .frame(width: 248, height: Self.panelHeight, alignment: .topLeading)

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(width: 1, height: Self.panelHeight)

                // Panel 3: Top-3 Outbound Nodes Horizontal Bar Chart (always 3 fixed slots)
                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 6) {
                        Text("出口分布 Top 3")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(EgressTheme.secondaryText)
                        Spacer(minLength: 4)
                        Text(s.rankedByRate ? "按实时带宽" : "按累计流量")
                            .font(.system(size: 10, weight: .medium))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                    .frame(height: 14)

                    let maxVal = max(1, s.topOutbounds.first?.value ?? 1)
                    VStack(spacing: 2) {
                        ForEach(0..<3, id: \.self) { idx in
                            if idx < s.topOutbounds.count {
                                let item = s.topOutbounds[idx]
                                let hasBarValue = item.value > 0
                                let ratio = hasBarValue ? min(1.0, max(0.08, Double(item.value) / Double(maxVal))) : 0
                                let barColor: Color = item.isReject ? EgressTheme.destructive : (item.isDirect ? EgressTheme.teal : EgressTheme.accent)
                                let isSelected = activeFilter == item.filterQuery

                                Button {
                                    onSelectNodeFilter(item.filterQuery)
                                } label: {
                                    HStack(spacing: 6) {
                                        Text(item.label)
                                            .font(.system(size: 11, weight: isSelected ? .semibold : .medium))
                                            .foregroundStyle(isSelected ? EgressTheme.accentText : (hasBarValue ? EgressTheme.primaryText : EgressTheme.secondaryText))
                                            .lineLimit(1)
                                            .truncationMode(.tail)
                                            .frame(width: 112, alignment: .leading)

                                        GeometryReader { geo in
                                            ZStack(alignment: .leading) {
                                                Capsule()
                                                    .fill(EgressTheme.bentoInsetSurface)
                                                if hasBarValue {
                                                    Capsule()
                                                        .fill(barColor.opacity(isSelected ? 0.95 : 0.72))
                                                        .frame(width: max(5, geo.size.width * ratio))
                                                }
                                            }
                                        }
                                        .frame(height: 5)

                                        Text(s.rankedByRate ? MenuBarSpeedFormatter.format(item.value) : ByteFormat.bytes(item.value))
                                            .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                                            .foregroundStyle(hasBarValue ? EgressTheme.secondaryText : EgressTheme.tertiaryText)
                                            .lineLimit(1)
                                            .frame(width: 58, alignment: .trailing)
                                    }
                                    .frame(height: 14)
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)
                                .help("点击按「\(item.label)」筛选连接")
                            } else {
                                HStack(spacing: 6) {
                                    Text("—")
                                        .font(.system(size: 11))
                                        .foregroundStyle(EgressTheme.tertiaryText.opacity(0.6))
                                        .frame(width: 112, alignment: .leading)
                                    Capsule()
                                        .fill(EgressTheme.bentoInsetSurface.opacity(0.65))
                                        .frame(height: 5)
                                    Text(s.rankedByRate ? "0 B/s" : "0 B")
                                        .font(.system(size: 10.5).monospacedDigit())
                                        .foregroundStyle(EgressTheme.tertiaryText.opacity(0.55))
                                        .lineLimit(1)
                                        .frame(width: 58, alignment: .trailing)
                                }
                                .frame(height: 14)
                            }
                        }
                    }
                }
                .frame(width: 246, height: Self.panelHeight, alignment: .topLeading)
            }
            .frame(height: Self.panelHeight)
        }
    }

    private func stackedSplitBar(proxy: Int, direct: Int, reject: Int) -> some View {
        let total = proxy + direct + reject
        return GeometryReader { geo in
            if total <= 0 {
                Capsule().fill(EgressTheme.bentoInsetSurface)
            } else {
                let segments: [(count: Int, color: Color)] = [
                    (proxy, EgressTheme.accent),
                    (direct, EgressTheme.teal),
                    (reject, EgressTheme.destructive),
                ].filter { $0.count > 0 }
                let gapTotal = CGFloat(max(0, segments.count - 1)) * 2
                let usable = max(1, geo.size.width - gapTotal)
                HStack(spacing: 2) {
                    ForEach(Array(segments.enumerated()), id: \.offset) { _, seg in
                        let w = max(4, usable * (CGFloat(seg.count) / CGFloat(total)))
                        Capsule()
                            .fill(seg.color.opacity(0.85))
                            .frame(width: w)
                    }
                }
            }
        }
    }

    private func legendDot(color: Color, label: String, pct: Int?) -> some View {
        HStack(spacing: 4) {
            Circle()
                .fill(color)
                .frame(width: 6, height: 6)
            if let pct {
                Text("\(label) (\(pct)%)")
                    .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                    .foregroundStyle(EgressTheme.secondaryText)
            } else {
                Text(label)
                    .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                    .foregroundStyle(EgressTheme.secondaryText)
            }
        }
    }
}

private struct ConnectionsThroughputSparkline: View {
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
                    let cur = pts[i]
                    let midX = (prev.x + cur.x) * 0.5
                    path.addCurve(
                        to: cur,
                        control1: CGPoint(x: midX, y: prev.y),
                        control2: CGPoint(x: midX, y: cur.y)
                    )
                }
                return path
            }

            // Subtle baseline hairline
            var baseline = Path()
            baseline.move(to: CGPoint(x: 0, y: size.height - bottomPad))
            baseline.addLine(to: CGPoint(x: size.width, y: size.height - bottomPad))
            context.stroke(baseline, with: .color(EgressTheme.divider), lineWidth: 0.75)

            let downPts = mapPoints(downValues)
            if downPts.count >= 2 {
                let line = smoothPath(downPts)
                var area = line
                area.addLine(to: CGPoint(x: downPts.last!.x, y: size.height - bottomPad))
                area.addLine(to: CGPoint(x: downPts.first!.x, y: size.height - bottomPad))
                area.closeSubpath()
                context.fill(
                    area,
                    with: .linearGradient(
                        Gradient(colors: [EgressTheme.accent.opacity(0.24), EgressTheme.accent.opacity(0.01)]),
                        startPoint: CGPoint(x: 0, y: topPad),
                        endPoint: CGPoint(x: 0, y: size.height)
                    )
                )
                context.stroke(line, with: .color(EgressTheme.accent), style: StrokeStyle(lineWidth: 1.5, lineCap: .round, lineJoin: .round))
            }

            let upPts = mapPoints(upValues)
            if upPts.count >= 2 {
                let line = smoothPath(upPts)
                context.stroke(line, with: .color(EgressTheme.teal.opacity(0.85)), style: StrokeStyle(lineWidth: 1.25, lineCap: .round, lineJoin: .round))
            }
        }
    }
}

// MARK: - Compact Table Row (~40pt tall)

private struct ConnectionRowView: View, Equatable {
    let conn: ProxyConnection
    let rate: ConnectionRateSample
    let friendlyRule: String
    let sourceLabel: String
    let ageText: String
    let onQuickRule: (String, String) -> Void
    let onCustomRule: (CustomRuleDraft) -> Void
    let onClose: () -> Void

    static func == (lhs: ConnectionRowView, rhs: ConnectionRowView) -> Bool {
        lhs.conn == rhs.conn
            && lhs.rate == rhs.rate
            && lhs.friendlyRule == rhs.friendlyRule
            && lhs.sourceLabel == rhs.sourceLabel
            && lhs.ageText == rhs.ageText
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

    private var fullChainText: String {
        conn.chains.reversed().joined(separator: " → ")
    }

    private var compactRouteDisplay: (primary: String, hopsExtra: Int, tone: Color) {
        let ordered = Array(conn.chains.reversed())
        guard let first = ordered.first else {
            return ("—", 0, EgressTheme.secondaryText)
        }
        let leaf = ordered.last ?? first
        if conn.isReject {
            let text = ordered.count == 1 ? first : "\(first) → 拦截"
            return (text, 0, EgressTheme.destructive)
        }
        if conn.isDirect {
            if ordered.count <= 1 || first.uppercased() == "DIRECT" || first.contains("直连") {
                return ("🎯 全球直连", 0, EgressTheme.secondaryText)
            }
            return ("\(first) → 直连", 0, EgressTheme.secondaryText)
        }
        if ordered.count == 1 || first == leaf || (ordered.count == 2 && first.localizedCaseInsensitiveContains(leaf)) {
            return (first, 0, EgressTheme.teal)
        }
        let extra = max(0, ordered.count - 2)
        return ("\(first) → \(leaf)", extra, EgressTheme.teal)
    }

    var body: some View {
        let route = compactRouteDisplay
        let isUDP = conn.metadata.network.lowercased() == "udp"
        let hasLiveRate = rate.totalBytesPerSec > 0

        HStack(spacing: 10) {
            // Column 1: Target + Protocol + Source / Friendly Rule
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 5) {
                    Text(conn.metadata.destinationPort.isEmpty
                         ? conn.metadata.displayHost
                         : "\(conn.metadata.displayHost):\(conn.metadata.destinationPort)")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                        .truncationMode(.middle)

                    Text(conn.metadata.network.isEmpty ? "TCP" : conn.metadata.network.uppercased())
                        .font(.system(size: 9.5, weight: .bold, design: .monospaced))
                        .foregroundStyle(isUDP ? EgressTheme.teal : EgressTheme.accentText)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(
                            (isUDP ? EgressTheme.teal.opacity(0.14) : EgressTheme.accentSoft),
                            in: Capsule()
                        )
                }

                HStack(spacing: 5) {
                    if !sourceLabel.isEmpty {
                        Text(sourceLabel)
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(1)
                    }
                    if !sourceLabel.isEmpty && !friendlyRule.isEmpty {
                        Text("·")
                            .font(.system(size: 11))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                    if !friendlyRule.isEmpty {
                        Text(friendlyRule)
                            .font(.system(size: 11))
                            .foregroundStyle(EgressTheme.tertiaryText)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            // Column 2: Condensed Outbound Policy -> Exit Node
            HStack(spacing: 4) {
                Text(route.primary)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(route.tone)
                    .lineLimit(1)
                    .truncationMode(.tail)
                if route.hopsExtra > 0 {
                    Text("+\(route.hopsExtra)")
                        .font(.system(size: 9.5, weight: .semibold).monospacedDigit())
                        .foregroundStyle(EgressTheme.tertiaryText)
                        .padding(.horizontal, 4)
                        .padding(.vertical, 1)
                        .background(EgressTheme.bentoInsetSurface, in: Capsule())
                }
            }
            .frame(width: ConnectionTableColumns.routeWidth, alignment: .leading)
            .help(fullChainText.isEmpty ? route.primary : "完整链路：\(fullChainText)")

            // Column 3: Real-Time Bandwidth (always /s)
            Group {
                if hasLiveRate {
                    VStack(alignment: .trailing, spacing: 1.5) {
                        Text("↓ \(MenuBarSpeedFormatter.format(rate.downBytesPerSec))")
                            .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(rate.downBytesPerSec > 0 ? EgressTheme.accentText : EgressTheme.tertiaryText)
                            .lineLimit(1)
                        Text("↑ \(MenuBarSpeedFormatter.format(rate.upBytesPerSec))")
                            .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                            .foregroundStyle(rate.upBytesPerSec > 0 ? EgressTheme.teal : EgressTheme.tertiaryText)
                            .lineLimit(1)
                    }
                } else {
                    Text("0 B/s")
                        .font(.system(size: 11).monospacedDigit())
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
            }
            .frame(width: ConnectionTableColumns.rateWidth, alignment: .trailing)

            // Column 4: Cumulative Transfer Bytes
            VStack(alignment: .trailing, spacing: 1.5) {
                Text("↓ \(ByteFormat.bytes(conn.download))")
                    .font(.system(size: 11.5, weight: .medium).monospacedDigit())
                    .foregroundStyle(EgressTheme.primaryText.opacity(0.86))
                    .lineLimit(1)
                Text("↑ \(ByteFormat.bytes(conn.upload))")
                    .font(.system(size: 10.5).monospacedDigit())
                    .foregroundStyle(EgressTheme.secondaryText)
                    .lineLimit(1)
            }
            .frame(width: ConnectionTableColumns.totalWidth, alignment: .trailing)

            // Column 5: Connection Age
            Text(ageText)
                .font(.system(size: 11).monospacedDigit())
                .foregroundStyle(EgressTheme.tertiaryText)
                .lineLimit(1)
                .frame(width: ConnectionTableColumns.ageWidth, alignment: .trailing)

            // Column 6: Quick Rule + Close
            HStack(spacing: 4) {
                Menu {
                    quickRuleMenuItems
                } label: {
                    Image(systemName: "plus.circle")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .frame(width: 22, height: 22)
                        .contentShape(Circle())
                }
                .menuStyle(.borderlessButton)
                .menuIndicator(.hidden)
                .fixedSize()
                .egressHover(cornerRadius: 11)
                .help("为此连接快速添加规则")

                Button(action: onClose) {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 13.5))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .frame(width: 22, height: 22)
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .egressHover(cornerRadius: 11)
                .help("断开此连接")
            }
            .frame(width: ConnectionTableColumns.actionsWidth, alignment: .trailing)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 6)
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
