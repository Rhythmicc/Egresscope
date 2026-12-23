import SwiftUI

struct ProxiesTabView: View {
    @EnvironmentObject private var appState: IOSAppState
    @State private var segment = 0 // 0 = 策略切换, 1 = 智能选路
    @State private var expandedGroups: Set<String> = ["🚀 节点选择", "🇺🇸 美国"]
    @State private var selectedSmartGroup: String = ""
    @State private var testingGroup: String?

    private var proxyGroups: [ProxyNode] {
        appState.proxies.values
            .filter { $0.isGroup && $0.name != "GLOBAL" }
            .sorted { lhs, rhs in
                let order = ["🚀 节点选择", "💬 Ai平台", "🇺🇸 美国", "🇯🇵 日本", "🇭🇰 香港", "🇸🇬 狮城", "🇨🇳 台湾", "🇬🇧 英国"]
                let li = order.firstIndex(of: lhs.name) ?? 999
                let ri = order.firstIndex(of: rhs.name) ?? 999
                if li != ri { return li < ri }
                return lhs.name < rhs.name
            }
    }

    private var activeSmartGroup: SmartGroupSnapshot? {
        appState.smartStatus.groups.first(where: { $0.name == selectedSmartGroup }) ?? appState.smartStatus.groups.first
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                Picker("视图", selection: $segment) {
                    Text("策略切换").tag(0)
                    Text("智能选路").tag(1)
                }
                .pickerStyle(.segmented)
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(IOSTheme.pageBackground)

                ScrollView {
                    if segment == 0 {
                        groupsView
                    } else {
                        smartRoutingView
                    }
                }
                .background(IOSTheme.pageBackground)
            }
            .navigationTitle("节点与选路")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        Task {
                            await appState.refreshProxies()
                            await appState.refreshSmartStatus()
                        }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                    }
                }
            }
            .onAppear {
                if selectedSmartGroup.isEmpty, let first = appState.smartStatus.groups.first {
                    selectedSmartGroup = first.name
                }
            }
        }
    }

    // MARK: - 策略切换

    private var groupsView: some View {
        LazyVStack(spacing: 10) {
            if proxyGroups.isEmpty {
                IOSCard(padding: 20) {
                    VStack(spacing: 8) {
                        Image(systemName: "network.slash")
                            .font(.title2)
                            .foregroundStyle(.secondary)
                        Text(appState.isConnected ? "暂无可用策略组" : "连接 VPN 后可查看并切换节点")
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                    }
                    .frame(maxWidth: .infinity)
                }
            } else {
                ForEach(proxyGroups) { group in
                    proxyGroupCard(group)
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.bottom, 16)
    }

    private func proxyGroupCard(_ group: ProxyNode) -> some View {
        let isOpen = expandedGroups.contains(group.name)
        let members = group.all ?? []
        let selectable = group.type.lowercased() == "selector" || group.type.lowercased() == "smart"

        return IOSCard(padding: 12) {
            VStack(alignment: .leading, spacing: 10) {
                Button {
                    withAnimation(.easeInOut(duration: 0.18)) {
                        if isOpen { expandedGroups.remove(group.name) } else { expandedGroups.insert(group.name) }
                    }
                } label: {
                    HStack(spacing: 10) {
                        VStack(alignment: .leading, spacing: 3) {
                            HStack(spacing: 6) {
                                Text(group.name)
                                    .font(.subheadline.weight(.semibold))
                                    .foregroundStyle(.primary)
                                StatusPill(text: group.type, tint: group.type == "Smart" ? IOSTheme.accent : .secondary)
                            }
                            Text("当前：\(group.now ?? "—")")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                        }
                        Spacer()
                        if testingGroup == group.name {
                            ProgressView().scaleEffect(0.75)
                        } else {
                            Button {
                                Task {
                                    testingGroup = group.name
                                    await appState.testGroupDelay(group: group.name)
                                    testingGroup = nil
                                }
                            } label: {
                                Image(systemName: "bolt.horizontal.circle")
                                    .foregroundStyle(IOSTheme.accent)
                            }
                            .buttonStyle(.borderless)
                        }
                        Image(systemName: isOpen ? "chevron.up" : "chevron.down")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.secondary)
                    }
                }
                .buttonStyle(.plain)

                if isOpen && !members.isEmpty {
                    Divider()
                    LazyVStack(spacing: 6) {
                        ForEach(members, id: \.self) { memberName in
                            let selected = group.now == memberName
                            let nodeDelay = appState.proxies[memberName]?.latestDelay
                            Button {
                                guard selectable else { return }
                                Task { await appState.selectProxy(group: group.name, target: memberName) }
                            } label: {
                                HStack(spacing: 8) {
                                    Image(systemName: selected ? "checkmark.circle.fill" : "circle")
                                        .font(.caption)
                                        .foregroundStyle(selected ? IOSTheme.accent : .secondary.opacity(0.5))
                                    Text(memberName)
                                        .font(.footnote.weight(selected ? .semibold : .regular))
                                        .foregroundStyle(.primary)
                                        .lineLimit(1)
                                    Spacer()
                                    DelayBadge(ms: nodeDelay)
                                }
                                .padding(.horizontal, 10)
                                .padding(.vertical, 8)
                                .background(
                                    selected ? IOSTheme.accent.opacity(0.12) : IOSTheme.subtleFill.opacity(0.55),
                                    in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                                )
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
            }
        }
    }

    // MARK: - 智能选路 & 同城锚定

    private var smartRoutingView: some View {
        let smart = appState.smartStatus
        let eval = smart.evaluation
        let hasEval = eval.samples > 0
        let hasUrlEval = hasEval && eval.urlTestEvalSamples > 0
        let hasHashEval = hasEval && eval.hashEvalSamples > 0

        return LazyVStack(spacing: 10) {
            // KPI 2x2
            LazyVGrid(columns: [GridItem(.flexible(), spacing: 8), GridItem(.flexible(), spacing: 8)], spacing: 8) {
                smartKPI("选路算法", smart.algorithm, "\(smart.groups.count) 组 · \(smart.trackedSites) 站", .primary)
                smartKPI("累计决策", "\(smart.totalDecisions)", "观测 \(eval.samples) · 覆盖 \(hasEval ? String(format: "%.1f%%", eval.baselineCoverage) : "—")", IOSTheme.accent)
                smartKPI("实测成功率", hasEval ? String(format: "%.1f%%", eval.smartSuccessRate) : "—", "挽救 \(eval.failoversRescued) 次", IOSTheme.green)
                smartKPI("实测 TTFB", eval.smartAvgTtfbMs > 0 ? String(format: "%.0f ms", eval.smartAvgTtfbMs) : "—",
                         eval.smartP50TtfbMs > 0 ? String(format: "P50 %.0f / P95 %.0f", eval.smartP50TtfbMs, eval.smartP95TtfbMs) : "等待流量", .primary)
            }

            // 影子基线对照卡
            IOSCard(padding: 12) {
                VStack(alignment: .leading, spacing: 8) {
                    HStack {
                        Text("影子基线对照（100% 智能流量）")
                            .font(.subheadline.weight(.semibold))
                        Spacer()
                        Button("重置学习") {
                            Task { await appState.resetSmartRouting(group: nil) }
                        }
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(IOSTheme.red)
                    }
                    shadowCompareCard(
                        title: "最佳 (URLTest 影子)",
                        successRate: hasUrlEval ? String(format: "%.1f%%", eval.urlTestEstSuccessRate) : "—",
                        avgTtfb: hasUrlEval && eval.urlTestEstAvgTtfbMs > 0 ? String(format: "%.0f ms", eval.urlTestEstAvgTtfbMs) : "—",
                        savedMs: hasUrlEval ? String(format: "%+.1f ms", eval.savedVsUrlTestMs) : "—",
                        avoided: hasUrlEval ? String(format: "%+.1f 次", eval.failuresAvoidedVsUrlTest) : "—",
                        good: eval.savedVsUrlTestMs >= 0
                    )
                    shadowCompareCard(
                        title: "均衡 (ConsistentHash 影子)",
                        successRate: hasHashEval ? String(format: "%.1f%%", eval.hashEstSuccessRate) : "—",
                        avgTtfb: hasHashEval && eval.hashEstAvgTtfbMs > 0 ? String(format: "%.0f ms", eval.hashEstAvgTtfbMs) : "—",
                        savedMs: hasHashEval ? String(format: "%+.1f ms", eval.savedVsHashMs) : "—",
                        avoided: hasHashEval ? String(format: "%+.1f 次", eval.failuresAvoidedVsHash) : "—",
                        good: eval.savedVsHashMs >= 0
                    )
                }
            }

            // 地区智能组切换
            if !smart.groups.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(smart.groups) { g in
                            let active = g.name == activeSmartGroup?.name
                            Button {
                                selectedSmartGroup = g.name
                            } label: {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(g.name)
                                        .font(.caption.weight(.semibold))
                                    Text("\(g.activeCity.isEmpty ? "" : "\(g.activeCity) · ")\(g.decisions) 次")
                                        .font(.caption2.monospacedDigit())
                                        .opacity(0.8)
                                }
                                .foregroundStyle(active ? .white : .primary)
                                .padding(.horizontal, 12)
                                .padding(.vertical, 7)
                                .background(active ? IOSTheme.accent : IOSTheme.cardBackground, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
            }

            if let group = activeSmartGroup {
                IOSCard(padding: 12) {
                    VStack(alignment: .leading, spacing: 10) {
                        HStack {
                            VStack(alignment: .leading, spacing: 2) {
                                Text("\(group.name) · 节点评分榜")
                                    .font(.subheadline.weight(.semibold))
                                HStack(spacing: 6) {
                                    if !group.activeCity.isEmpty {
                                        StatusPill(text: "锚定城市：\(group.activeCity)", tint: IOSTheme.accent)
                                    }
                                    Text("首选 \(group.activeBest.isEmpty ? "—" : group.activeBest)")
                                        .font(.caption2)
                                        .foregroundStyle(.secondary)
                                        .lineLimit(1)
                                }
                            }
                            Spacer()
                            Button("重置本组") {
                                Task { await appState.resetSmartRouting(group: group.name) }
                            }
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(IOSTheme.red)
                        }

                        ForEach(Array(group.nodes.enumerated()), id: \.element.id) { idx, node in
                            smartNodeRow(rank: idx + 1, node: node, anchorCity: group.activeCity)
                        }
                    }
                }

                if !group.sites.isEmpty {
                    IOSCard(padding: 12) {
                        VStack(alignment: .leading, spacing: 8) {
                            Text("站点学习记忆（\(group.sites.count)/\(group.siteCount)）")
                                .font(.subheadline.weight(.semibold))
                            ForEach(group.sites.prefix(15)) { site in
                                VStack(alignment: .leading, spacing: 3) {
                                    Text(site.site)
                                        .font(.caption.weight(.semibold).monospaced())
                                        .foregroundStyle(IOSTheme.accent)
                                    Text(site.preferredNode)
                                        .font(.caption2)
                                        .foregroundStyle(.secondary)
                                        .lineLimit(1)
                                    HStack(spacing: 12) {
                                        Text(site.ttfbMs > 0 ? String(format: "TTFB %.0f ms", site.ttfbMs) : "TTFB —")
                                        Text(String(format: "成功率 %.1f%%", site.successRate))
                                        Text("样本 \(site.samples)")
                                    }
                                    .font(.caption2.monospacedDigit())
                                    .foregroundStyle(.secondary)
                                }
                                .padding(8)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(IOSTheme.subtleFill.opacity(0.55), in: RoundedRectangle(cornerRadius: 8))
                            }
                        }
                    }
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.bottom, 16)
    }

    private func smartKPI(_ title: String, _ value: String, _ sub: String, _ tint: Color) -> some View {
        IOSCard(padding: 11) {
            VStack(alignment: .leading, spacing: 3) {
                Text(title).font(.caption2).foregroundStyle(.secondary)
                Text(value).font(.subheadline.weight(.bold).monospacedDigit()).foregroundStyle(tint).lineLimit(1).minimumScaleFactor(0.75)
                Text(sub).font(.caption2.monospacedDigit()).foregroundStyle(.secondary).lineLimit(1)
            }
        }
    }

    private func shadowCompareCard(title: String, successRate: String, avgTtfb: String, savedMs: String, avoided: String, good: Bool) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title).font(.caption.weight(.semibold))
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text("估算成功率").font(.caption2).foregroundStyle(.secondary)
                    Text(successRate).font(.caption.weight(.semibold).monospacedDigit())
                }
                Spacer()
                VStack(alignment: .leading, spacing: 2) {
                    Text("估算 TTFB").font(.caption2).foregroundStyle(.secondary)
                    Text(avgTtfb).font(.caption.weight(.semibold).monospacedDigit())
                }
                Spacer()
                VStack(alignment: .leading, spacing: 2) {
                    Text("预估节省").font(.caption2).foregroundStyle(.secondary)
                    Text(savedMs).font(.caption.weight(.semibold).monospacedDigit()).foregroundStyle(good ? IOSTheme.green : IOSTheme.orange)
                }
                Spacer()
                VStack(alignment: .trailing, spacing: 2) {
                    Text("避免失败").font(.caption2).foregroundStyle(.secondary)
                    Text(avoided).font(.caption.weight(.semibold).monospacedDigit()).foregroundStyle(IOSTheme.green)
                }
            }
        }
        .padding(10)
        .background(IOSTheme.subtleFill.opacity(0.55), in: RoundedRectangle(cornerRadius: 10))
    }

    private func smartNodeRow(rank: Int, node: SmartNodeSnapshot, anchorCity: String) -> some View {
        let offline = node.reason == "节点离线"
        let dimmed = node.circuitOpen || offline
        let scoreColor: Color = dimmed ? IOSTheme.red : (node.score >= 55 ? IOSTheme.green : (node.score >= 30 ? IOSTheme.orange : IOSTheme.red))

        return VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Text("#\(rank)")
                    .font(.caption2.weight(.bold).monospacedDigit())
                    .foregroundStyle(rank == 1 && !dimmed ? IOSTheme.accent : .secondary)
                    .frame(width: 24, alignment: .leading)
                Text(node.name)
                    .font(.caption.weight(.semibold))
                    .lineLimit(1)
                if !node.city.isEmpty {
                    StatusPill(text: node.city, tint: node.city == anchorCity ? IOSTheme.accent : .secondary)
                }
                Spacer(minLength: 4)
                Text(String(format: "%.1f", node.score))
                    .font(.caption.weight(.bold).monospacedDigit())
                    .foregroundStyle(scoreColor)
            }
            HStack(spacing: 8) {
                Text(node.ttfbMs > 0 ? String(format: "TTFB %.0fms", node.ttfbMs) : "TTFB —")
                Text(node.urlTestMs > 0 && node.urlTestMs < 65535 ? "Ping \(node.urlTestMs)ms" : "Ping —")
                Text(String(format: "%.1f%%", node.successRate))
                Text("n=\(node.samples)")
                Spacer()
                StatusPill(
                    text: node.circuitOpen ? "熔断 \(node.cooldownSec)s" : node.reason,
                    tint: dimmed ? IOSTheme.red : .secondary
                )
            }
            .font(.caption2.monospacedDigit())
            .foregroundStyle(.secondary)
        }
        .padding(9)
        .opacity(dimmed ? 0.68 : 1.0)
        .background(
            (rank == 1 && !dimmed) ? IOSTheme.accent.opacity(0.10) : IOSTheme.subtleFill.opacity(0.5),
            in: RoundedRectangle(cornerRadius: 10, style: .continuous)
        )
    }
}
