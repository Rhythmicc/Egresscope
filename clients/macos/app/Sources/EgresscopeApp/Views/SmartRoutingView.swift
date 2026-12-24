import SwiftUI

struct SmartRoutingView: View {
    @EnvironmentObject private var appState: AppState
    @State private var selectedGroupName: String = ""

    private var smart: SmartStatus { appState.smartStatus }
    private var activeGroup: SmartGroupSnapshot? {
        smart.groups.first(where: { $0.name == selectedGroupName }) ?? smart.groups.first
    }

    var body: some View {
        ScrollView {
            VStack(spacing: 14) {
                summaryHeaderCard

                if smart.groups.isEmpty {
                    WorkspaceEmptyState(
                        title: "等待智能选路数据",
                        symbol: "cpu"
                    ) {
                        Button("刷新状态") {
                            Task { await appState.refreshSmartStatus(userInitiated: true) }
                        }
                        .secondaryGlassButton()
                    }
                } else {
                    groupSelectorBar
                    if let group = activeGroup {
                        nodesRankingCard(group)
                        siteMemoryCard(group)
                    }
                }
            }
            .frame(maxWidth: EgressTheme.contentWidth)
            .padding(.horizontal, EgressTheme.inset)
            .padding(.bottom, EgressTheme.inset)
            .frame(maxWidth: .infinity)
        }
        .egressScrollEdgeEffect()
        .onAppear {
            if selectedGroupName.isEmpty, let first = smart.groups.first {
                selectedGroupName = first.name
            }
            Task { await appState.refreshSmartStatus() }
        }
        .onChange(of: smart.groups.map(\.name)) {
            if !smart.groups.contains(where: { $0.name == selectedGroupName }) {
                selectedGroupName = smart.groups.first?.name ?? ""
            }
        }
    }

    private var summaryHeaderCard: some View {
        WorkspaceCard(inset: 16, radius: 18, style: .clear) {
            VStack(alignment: .leading, spacing: 12) {
                HStack(alignment: .center, spacing: 10) {
                    Image(systemName: "cpu.fill")
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(EgressTheme.accent)
                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 8) {
                            Text("Egresscope 在线智能选路")
                                .font(.system(size: 16, weight: .semibold))
                                .foregroundStyle(EgressTheme.primaryText)
                            Text(smart.algorithm)
                                .font(.system(size: 11, weight: .medium, design: .monospaced))
                                .foregroundStyle(EgressTheme.accent)
                                .padding(.horizontal, 8)
                                .padding(.vertical, 2)
                                .background(EgressTheme.accent.opacity(0.12), in: Capsule())
                        }
                        Text("实时采集真实连接 TTFB、失败率与并发负载，按站点记忆并自动执行首包故障转移")
                            .font(.system(size: 12))
                            .foregroundStyle(EgressTheme.secondaryText)
                    }
                    Spacer(minLength: 8)
                    Button("重置全部") {
                        Task { await appState.resetSmartRouting(group: nil) }
                    }
                    .secondaryGlassButton()
                    .controlSize(.small)
                }

                HStack(spacing: 12) {
                    metricPill(title: "累计决策", value: "\(smart.totalDecisions)", tint: EgressTheme.accent)
                    metricPill(title: "自动救回", value: "\(smart.totalFailovers)", tint: EgressTheme.teal)
                    metricPill(title: "记忆站点", value: "\(smart.trackedSites)", tint: .purple)
                    metricPill(title: "脱敏样本", value: "\(smart.telemetryCount)", tint: EgressTheme.secondaryText)
                }
            }
        }
    }

    private func metricPill(title: String, value: String, tint: Color) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title)
                .font(.system(size: 11))
                .foregroundStyle(EgressTheme.secondaryText)
            Text(value)
                .font(.system(size: 16, weight: .bold, design: .rounded).monospacedDigit())
                .foregroundStyle(tint)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(EgressTheme.primaryText.opacity(0.045), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
    }

    private var groupSelectorBar: some View {
        HStack(spacing: 8) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    ForEach(smart.groups) { g in
                        let selected = g.name == activeGroup?.name
                        Button {
                            selectedGroupName = g.name
                        } label: {
                            HStack(spacing: 6) {
                                Text(g.name)
                                    .font(.system(size: 13, weight: selected ? .semibold : .medium))
                                Text("\(g.memberCount)")
                                    .font(.system(size: 11).monospacedDigit())
                                    .opacity(0.75)
                            }
                            .foregroundStyle(selected ? Color.white : EgressTheme.primaryText)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .background(
                                selected ? EgressTheme.accent : EgressTheme.primaryText.opacity(0.06),
                                in: Capsule()
                            )
                        }
                        .buttonStyle(.plain)
                    }
                }
            }

            if let group = activeGroup {
                Button("重置本组") {
                    Task { await appState.resetSmartRouting(group: group.name) }
                }
                .secondaryGlassButton()
                .controlSize(.small)
                .fixedSize()
            }
        }
    }

    private func nodesRankingCard(_ group: SmartGroupSnapshot) -> some View {
        WorkspaceCard(inset: 16, radius: 18, style: .clear) {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Text("实时节点评分（\(group.name)）")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                    Spacer()
                    Text("决策 \(group.decisions) 次 · 故障切换 \(group.failovers) 次")
                        .font(.system(size: 12).monospacedDigit())
                        .foregroundStyle(EgressTheme.secondaryText)
                }

                LazyVStack(spacing: 8) {
                    ForEach(Array(group.nodes.enumerated()), id: \.element.id) { idx, node in
                        nodeRow(rank: idx + 1, node: node)
                    }
                }
            }
        }
    }

    private func nodeRow(rank: Int, node: SmartNodeSnapshot) -> some View {
        let scoreColor: Color = node.circuitOpen ? .red : (node.score >= 75 ? EgressTheme.teal : (node.score >= 45 ? .orange : .red))
        return HStack(spacing: 12) {
            Text("#\(rank)")
                .font(.system(size: 12, weight: .semibold, design: .monospaced))
                .foregroundStyle(EgressTheme.secondaryText)
                .frame(width: 24, alignment: .leading)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(node.name)
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                    if node.pinned {
                        Text("固定")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 1)
                            .background(EgressTheme.accent, in: Capsule())
                    }
                    if node.circuitOpen {
                        Text("熔断 \(node.cooldownSec)s")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(.red)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 1)
                            .background(Color.red.opacity(0.14), in: Capsule())
                    } else if !node.reason.isEmpty {
                        Text(node.reason)
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 1)
                            .background(EgressTheme.primaryText.opacity(0.07), in: Capsule())
                    }
                }
                HStack(spacing: 12) {
                    Text(node.ttfbMs > 0 ? String(format: "TTFB %.0fms", node.ttfbMs) : "TTFB 待采样")
                    Text(node.urlTestMs > 0 && node.urlTestMs < 65535 ? "Ping \(node.urlTestMs)ms" : "Ping -")
                    Text(String(format: "成功率 %.1f%%", node.successRate))
                    Text("样本 \(node.samples)")
                    if node.activeConns > 0 {
                        Text("并发 \(node.activeConns)")
                    }
                }
                .font(.system(size: 11.5).monospacedDigit())
                .foregroundStyle(EgressTheme.secondaryText)
            }

            Spacer(minLength: 8)

            Text(String(format: "%.1f", node.score))
                .font(.system(size: 14, weight: .bold, design: .rounded).monospacedDigit())
                .foregroundStyle(scoreColor)
                .padding(.horizontal, 10)
                .padding(.vertical, 4)
                .background(scoreColor.opacity(0.13), in: Capsule())
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(EgressTheme.primaryText.opacity(0.035), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private func siteMemoryCard(_ group: SmartGroupSnapshot) -> some View {
        WorkspaceCard(inset: 16, radius: 18, style: .clear) {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Text("站点偏好记忆（Per-Site Memory）")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                    Spacer()
                    Text("共 \(group.siteCount) 个站点")
                        .font(.system(size: 12).monospacedDigit())
                        .foregroundStyle(EgressTheme.secondaryText)
                }

                if group.sites.isEmpty {
                    Text("暂无站点记忆。正常浏览后，引擎会自动记录各域名表现最稳的节点出口。")
                        .font(.system(size: 12.5))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .padding(.vertical, 4)
                } else {
                    LazyVStack(spacing: 6) {
                        ForEach(group.sites) { site in
                            HStack(spacing: 10) {
                                Text(site.site)
                                    .font(.system(size: 13, weight: .medium, design: .monospaced))
                                    .foregroundStyle(EgressTheme.primaryText)
                                    .lineLimit(1)
                                Image(systemName: "arrow.right")
                                    .font(.system(size: 10))
                                    .foregroundStyle(EgressTheme.secondaryText)
                                Text(site.preferredNode)
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(EgressTheme.accent)
                                    .lineLimit(1)
                                Spacer(minLength: 8)
                                Text(site.ttfbMs > 0 ? String(format: "%.0fms", site.ttfbMs) : "-")
                                    .font(.system(size: 12).monospacedDigit())
                                    .foregroundStyle(EgressTheme.secondaryText)
                                Text(String(format: "%.0f%% · %d次", site.successRate, site.samples))
                                    .font(.system(size: 12).monospacedDigit())
                                    .foregroundStyle(EgressTheme.secondaryText)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 6)
                            .background(EgressTheme.primaryText.opacity(0.03), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        }
                    }
                }
            }
        }
    }
}
