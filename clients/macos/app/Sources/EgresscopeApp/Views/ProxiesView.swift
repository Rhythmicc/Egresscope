import SwiftUI

struct ProxiesView: View {
    @EnvironmentObject private var appState: AppState
    @State private var query = ""
    @State private var viewMode = "groups"
    @State private var expandedGroups: Set<String> = []
    @State private var testingAll = false
    let addProfile: (ProfileSource) -> Void

    var body: some View {
        VStack(spacing: 12) {
            toolbar
                .padding(.top, 4)
                .padding(.horizontal, EgressTheme.inset)

            if !appState.status.proxyRunning {
                WorkspaceEmptyState(title: "网络代理未开启", symbol: "bolt.slash") {
                    Button("开启网络代理") { Task { await appState.toggleCoreRunning() } }
                        .primaryGlassButton()
                        .controlSize(.large)
                        .disabled(!appState.connected)
                }
            } else if !appState.status.hasActiveProfile {
                WorkspaceEmptyState(title: "暂无节点", symbol: "point.3.connected.trianglepath.dotted") {
                    GlassCluster(spacing: 10) {
                        Button("导入订阅链接") { addProfile(.subscription) }
                            .primaryGlassButton()
                        Button("导入本地 YAML") { addProfile(.localYAML) }
                            .secondaryGlassButton()
                    }
                    .controlSize(.large)
                }
            } else if viewMode == "smart" {
                SmartRoutingView()
            } else if visibleGroups.isEmpty {
                WorkspaceEmptyState(
                    title: query.isEmpty ? "暂无策略组" : "无匹配节点",
                    symbol: "magnifyingglass"
                ) {
                    if !query.isEmpty {
                        Button("清除搜索") { query = "" }
                            .secondaryGlassButton()
                    }
                }
            } else {
                ScrollView {
                    LazyVStack(spacing: 12) {
                        ForEach(visibleGroups) { group in
                            groupSection(group)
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
        .onChange(of: groups.map(\.name), initial: true) {
            if expandedGroups.isEmpty, let first = groups.first {
                expandedGroups.insert(first.name)
            }
        }
    }

    private var toolbar: some View {
        HStack(spacing: 12) {
            EgressSegmentedControl(
                title: "节点视图",
                selection: $viewMode,
                options: [
                    .init("策略组", value: "groups"),
                    .init("智能选路", value: "smart")
                ]
            )
            .frame(width: 176)

            if viewMode == "groups" {
                SearchFieldPill(placeholder: "搜索策略组或节点", text: $query)
                    .frame(minWidth: 160, idealWidth: 230, maxWidth: 280)
            }

            Spacer(minLength: 8)

            if viewMode == "groups" {
                Button {
                    testingAll = true
                    Task {
                        defer { testingAll = false }
                        for group in visibleGroups {
                            await appState.testGroupLatency(group: group.name)
                        }
                        appState.showToast("已完成 \(visibleGroups.count) 个策略组测速")
                    }
                } label: {
                    Label(testingAll ? "测速中…" : "全部测速", systemImage: "timer")
                }
                .secondaryGlassButton()
                .disabled(!appState.status.running || !appState.status.hasActiveProfile || visibleGroups.isEmpty
                          || testingAll || appState.testingLatencyGroup != nil)
                .fixedSize()
            } else {
                Button {
                    Task { await appState.refreshSmartStatus(userInitiated: true) }
                } label: {
                    Label("刷新评分", systemImage: "arrow.clockwise")
                }
                .secondaryGlassButton()
                .fixedSize()
            }
        }
    }

    private var groups: [ProxyNode] {
        appState.sortedProxyGroups
    }

    private var search: String { query.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var visibleGroups: [ProxyNode] { groups.filter { !members(of: $0).isEmpty } }

    private func members(of group: ProxyNode) -> [String] {
        let nodes = group.all ?? []
        if search.isEmpty || group.name.localizedCaseInsensitiveContains(search) { return nodes }
        return nodes.filter { $0.localizedCaseInsensitiveContains(search) }
    }

    private func groupSection(_ group: ProxyNode) -> some View {
        let expanded = expandedGroups.contains(group.name) || !search.isEmpty
        let nodes = members(of: group)
        return WorkspaceCard(inset: 0, radius: 20, style: .clear) {
            VStack(spacing: 0) {
                HStack(spacing: 12) {
                    Button {
                        if expandedGroups.contains(group.name) {
                            expandedGroups.remove(group.name)
                        } else {
                            expandedGroups.insert(group.name)
                        }
                    } label: {
                        HStack(spacing: 10) {
                            Image(systemName: expanded ? "chevron.down" : "chevron.right")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(EgressTheme.secondaryText)
                                .frame(width: 12)
                                .accessibilityHidden(true)
                            VStack(alignment: .leading, spacing: 3) {
                                HStack(spacing: 8) {
                                    Text(group.name)
                                        .font(.system(size: 18, weight: .semibold, design: .rounded))
                                        .foregroundStyle(EgressTheme.primaryText)
                                    Text(groupTypeBadge(group.type))
                                        .font(.caption.weight(.medium))
                                        .foregroundStyle(group.type == "Smart" ? EgressTheme.accent : EgressTheme.secondaryText)
                                        .padding(.horizontal, 7)
                                        .padding(.vertical, 2)
                                        .background((group.type == "Smart" ? EgressTheme.accent : EgressTheme.primaryText).opacity(0.10), in: Capsule())
                                }
                                if let selected = group.now {
                                    Text("→ \(selected)")
                                        .font(.system(size: 13.5))
                                        .foregroundStyle(EgressTheme.secondaryText)
                                        .lineLimit(1)
                                }
                            }
                            Spacer(minLength: 0)
                        }
                        .padding(.vertical, 4)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityValue(expanded ? "已展开" : "已折叠")
                    .disabled(!search.isEmpty)

                    Text("\(nodes.count) 项")
                        .font(.system(size: 13).monospacedDigit())
                        .foregroundStyle(EgressTheme.secondaryText)

                    Button {
                        Task { await appState.testGroupLatency(group: group.name) }
                    } label: {
                        Group {
                            if appState.testingLatencyGroup == group.name {
                                ProgressView().controlSize(.small).accessibilityLabel("测速中")
                            } else {
                                Image(systemName: "timer")
                                    .font(.system(size: 14, weight: .semibold))
                                    .foregroundStyle(EgressTheme.accent)
                                    .accessibilityLabel("测试本组延迟")
                            }
                        }
                        .frame(width: 28, height: 28)
                        .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .egressHover(cornerRadius: 8)
                    .opacity((testingAll || appState.testingLatencyGroup != nil) ? 0.48 : 1.0)
                    .disabled(testingAll || appState.testingLatencyGroup != nil)
                }
                .padding(.horizontal, 18)
                .padding(.vertical, 12)

                if expanded {
                    Rectangle()
                        .fill(EgressTheme.divider)
                        .frame(height: 1)
                    nodeGrid(group: group, nodes: nodes)
                        .padding(16)
                }
            }
        }
    }

    private func groupTypeBadge(_ rawType: String) -> String {
        switch rawType {
        case "Selector": return "手动"
        case "Smart": return "智能"
        case "URLTest": return "最佳"
        case "LoadBalance": return "均衡"
        case "Fallback": return "故障转移"
        default: return rawType
        }
    }

    @ViewBuilder
    private func nodeGrid(group: ProxyNode, nodes: [String]) -> some View {
        LazyVGrid(
            columns: [GridItem(.adaptive(minimum: 225, maximum: 340), spacing: 12)],
            spacing: 12
        ) {
            ForEach(nodes, id: \.self) { node in
                let meta = appState.proxies[node]
                ProxyNodeCard(
                    name: node,
                    proto: meta?.type ?? "",
                    selected: node == group.now,
                    selectable: group.type == "Selector",
                    delay: appState.groupDelays[node] ?? meta?.latestDelay,
                    testingBusy: testingAll || appState.testingLatencyGroup != nil,
                    onSelect: { Task { await appState.selectProxy(group: group.name, node: node) } },
                    onTest: { Task { await appState.testSingleLatency(node: node) } }
                )
            }
        }
    }
}

private struct ProxyNodeCard: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback

    let name: String
    let proto: String
    let selected: Bool
    let selectable: Bool
    let delay: Int?
    let testingBusy: Bool
    let onSelect: () -> Void
    let onTest: () -> Void

    var body: some View {
        let dark = colorScheme == .dark
        let solid = reduceTransparency || forceSolidFallback
        let shape = RoundedRectangle(cornerRadius: 14, style: .continuous)

        let core = VStack(alignment: .leading, spacing: 12) {
            Button {
                if selectable && !selected {
                    onSelect()
                }
            } label: {
                HStack(spacing: 8) {
                    Text(name)
                        .font(.system(size: 16.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    if selected {
                        Image(systemName: "checkmark.circle.fill")
                            .font(.subheadline)
                            .foregroundStyle(.white, EgressTheme.accent)
                            .accessibilityHidden(true)
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!selectable)
            .accessibilityAddTraits(selected ? .isSelected : [])

            HStack {
                Text(proto.isEmpty ? "NODE" : proto.uppercased())
                    .font(.system(size: 11.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(EgressTheme.secondaryText)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(EgressTheme.primaryText.opacity(dark ? 0.11 : 0.07), in: Capsule())

                Spacer(minLength: 8)

                LatencyBadge(delay: delay, action: onTest)
                    .disabled(testingBusy)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 14)

        styledCard(core, shape: shape, dark: dark, solid: solid)
    }

    @ViewBuilder
    private func styledCard<Content: View>(
        _ content: Content,
        shape: RoundedRectangle,
        dark: Bool,
        solid: Bool
    ) -> some View {
        content
            .background {
                ZStack {
                    shape.fill(EgressTheme.bentoSurface)
                    if selected {
                        shape.fill(EgressTheme.accentSoft)
                    }
                }
            }
            .overlay {
                shape.strokeBorder(
                    selected ? EgressTheme.accent : EgressTheme.border,
                    lineWidth: selected ? 1.5 : 1
                )
            }
            .egressHover(cornerRadius: 14)
    }
}
