import SwiftUI

enum RulesSubtab: String, CaseIterable, Identifiable {
    case custom
    case sets

    var id: String { rawValue }
}

struct CustomRuleDraft: Identifiable {
    let id: String?
    var content: String
    var placement: String
    var note: String
    var enabled: Bool

    init(
        id: String? = nil,
        content: String = "",
        placement: String = "before",
        note: String = "",
        enabled: Bool = true
    ) {
        self.id = id
        self.content = content
        self.placement = placement
        self.note = note
        self.enabled = enabled
    }
}

struct RuleSetDraft: Identifiable {
    let id: String?
    var name: String
    var url: String
    var policy: String
    var interval: Int
    var behavior: String
    var format: String
    var enabled: Bool

    init(
        id: String? = nil,
        name: String = "",
        url: String = "",
        policy: String = "🚀 节点选择",
        interval: Int = 86400,
        behavior: String = "classical",
        format: String = "text",
        enabled: Bool = true
    ) {
        self.id = id
        self.name = name
        self.url = url
        self.policy = policy
        self.interval = interval
        self.behavior = behavior
        self.format = format
        self.enabled = enabled
    }
}

enum QuickRuleHelper {
    private static let multiPartTLDs: Set<String> = [
        "com.cn", "net.cn", "org.cn", "gov.cn", "edu.cn", "ac.cn",
        "co.uk", "org.uk", "ac.uk", "co.jp", "ne.jp", "or.jp",
        "com.hk", "edu.hk", "com.tw", "edu.tw", "com.sg", "com.au"
    ]

    static func isIPAddress(_ host: String) -> Bool {
        let trimmed = host.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty { return false }
        if trimmed.contains(":") { return true }
        let parts = trimmed.split(separator: ".")
        guard parts.count == 4 else { return false }
        return parts.allSatisfy { Int($0).map { (0...255).contains($0) } ?? false }
    }

    static func suggestedRootDomain(for host: String) -> String {
        let cleaned = host
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .trimmingCharacters(in: CharacterSet(charactersIn: "."))
            .lowercased()
        guard !cleaned.isEmpty, !isIPAddress(cleaned) else { return cleaned }
        let labels = cleaned.split(separator: ".").map(String.init)
        guard labels.count > 2 else { return cleaned }
        let lastTwo = labels.suffix(2).joined(separator: ".")
        if multiPartTLDs.contains(lastTwo), labels.count >= 3 {
            return labels.suffix(3).joined(separator: ".")
        }
        return lastTwo
    }
}

struct RulesView: View {
    @EnvironmentObject private var appState: AppState
    @State private var subtab: RulesSubtab = .custom
    @State private var searchText: String = ""
    @State private var traceTarget: String = ""
    @State private var traceUDP: Bool = false
    @State private var customDraft: CustomRuleDraft?
    @State private var setDraft: RuleSetDraft?
    @State private var pendingDeleteCustom: CustomRuleItem?
    @State private var pendingDeleteSet: RuleSetItem?
    @State private var showResetConfirm: Bool = false

    private var workspace: RulesWorkspace { appState.rulesWorkspace }

    private var filteredCustomRules: [CustomRuleItem] {
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !q.isEmpty else { return workspace.customRules }
        return workspace.customRules.filter { r in
            r.content.localizedCaseInsensitiveContains(q)
                || r.note.localizedCaseInsensitiveContains(q)
                || r.policy.localizedCaseInsensitiveContains(q)
                || r.type.localizedCaseInsensitiveContains(q)
        }
    }

    private var filteredRuleSets: [RuleSetItem] {
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !q.isEmpty else { return workspace.ruleSets }
        return workspace.ruleSets.filter { rs in
            rs.name.localizedCaseInsensitiveContains(q)
                || rs.url.localizedCaseInsensitiveContains(q)
                || rs.policy.localizedCaseInsensitiveContains(q)
        }
    }

    var body: some View {
        VStack(spacing: 12) {
            topControls
                .frame(maxWidth: EgressTheme.contentWidth)
                .padding(.horizontal, EgressTheme.inset)
                .padding(.top, 4)
                .frame(maxWidth: .infinity)

            routeTraceBar
                .frame(maxWidth: EgressTheme.contentWidth)
                .padding(.horizontal, EgressTheme.inset)
                .frame(maxWidth: .infinity)

            ScrollView(.vertical, showsIndicators: true) {
                VStack(spacing: 14) {
                    if subtab == .custom {
                        customRulesSection
                    } else {
                        ruleSetsSection
                        fallbackSection
                    }
                }
                .frame(maxWidth: EgressTheme.contentWidth)
                .padding(.horizontal, EgressTheme.inset)
                .padding(.bottom, EgressTheme.inset)
                .frame(maxWidth: .infinity)
            }
            .egressScrollEdgeEffect()
        }
        .onAppear {
            if traceTarget.isEmpty, let prev = appState.routeTraceResult?.target {
                traceTarget = prev
            }
            if appState.connected {
                Task { await appState.refreshRules() }
            }
        }
        .sheet(item: $customDraft) { draft in
            CustomRuleEditorSheet(draft: draft)
                .environmentObject(appState)
        }
        .sheet(item: $setDraft) { draft in
            RuleSetEditorSheet(draft: draft)
                .environmentObject(appState)
        }
        .alert("删除自定义规则", isPresented: Binding(
            get: { pendingDeleteCustom != nil },
            set: { if !$0 { pendingDeleteCustom = nil } }
        )) {
            Button("取消", role: .cancel) { pendingDeleteCustom = nil }
            Button("删除", role: .destructive) {
                if let item = pendingDeleteCustom {
                    pendingDeleteCustom = nil
                    Task { await appState.deleteCustomRule(id: item.id) }
                }
            }
        } message: {
            if let item = pendingDeleteCustom {
                Text("将删除规则 \(item.content) 并立即热重载生效。")
            }
        }
        .alert("删除规则集", isPresented: Binding(
            get: { pendingDeleteSet != nil },
            set: { if !$0 { pendingDeleteSet = nil } }
        )) {
            Button("取消", role: .cancel) { pendingDeleteSet = nil }
            Button("删除", role: .destructive) {
                if let item = pendingDeleteSet {
                    pendingDeleteSet = nil
                    Task { await appState.deleteRuleSet(id: item.id) }
                }
            }
        } message: {
            if let item = pendingDeleteSet {
                Text("确定删除规则集「\(item.name)」并热重载吗？")
            }
        }
        .alert("恢复默认规则集", isPresented: $showResetConfirm) {
            Button("取消", role: .cancel) {}
            Button("恢复默认", role: .destructive) {
                Task { await appState.resetRuleSets() }
            }
        } message: {
            Text("将把规则集恢复为内置默认列表（共 37 项），你的自定义规则会被完整保留。")
        }
    }

    private var topControls: some View {
        HStack(spacing: 10) {
            EgressSegmentedControl(
                title: "规则视图",
                selection: $subtab,
                options: [
                    .init("自定义规则 (\(workspace.customRules.count))", value: RulesSubtab.custom),
                    .init("规则集 (\(workspace.summary.enabledRuleSetCount)/\(workspace.ruleSets.count))", value: RulesSubtab.sets)
                ]
            )
            .frame(width: 286)

            SearchFieldPill(
                placeholder: subtab == .custom ? "搜索域名 / 进程 / 策略 / 备注" : "搜索规则集名称 / 来源 / 策略",
                text: $searchText
            )
            .frame(maxWidth: 320)

            Spacer(minLength: 8)

            HStack(spacing: 8) {
                if subtab == .sets {
                    Button {
                        Task { await appState.refreshRuleSets() }
                    } label: {
                        if appState.refreshingRuleSets {
                            HStack(spacing: 6) {
                                ProgressView().controlSize(.small)
                                Text("刷新中")
                            }
                        } else {
                            Label("刷新规则源", systemImage: "arrow.clockwise")
                        }
                    }
                    .secondaryGlassButton()
                    .disabled(!appState.connected || !appState.status.running || appState.refreshingRuleSets)

                    Button("恢复默认") {
                        showResetConfirm = true
                    }
                    .secondaryGlassButton()
                    .disabled(!appState.connected)

                    Button {
                        setDraft = RuleSetDraft(
                            policy: workspace.availablePolicies.first ?? "🚀 节点选择"
                        )
                    } label: {
                        Label("添加规则集", systemImage: "plus")
                    }
                    .primaryGlassButton()
                    .disabled(!appState.connected)
                } else {
                    Button {
                        customDraft = CustomRuleDraft()
                    } label: {
                        Label("添加规则", systemImage: "plus")
                    }
                    .primaryGlassButton()
                    .disabled(!appState.connected)
                }
            }
            .fixedSize()
        }
    }

    private var routeTraceBar: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 8) {
                Image(systemName: "arrow.triangle.branch")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(EgressTheme.accent)
                TextField("输入域名、URL 或 IP 测试分流走向", text: $traceTarget)
                    .textFieldStyle(.plain)
                    .font(.system(size: 12.5, design: .monospaced))
                    .onSubmit {
                        Task { await appState.traceRoute(target: traceTarget, network: traceUDP ? "udp" : "tcp") }
                    }
                Button {
                    traceUDP.toggle()
                } label: {
                    Text(traceUDP ? "UDP" : "TCP")
                        .font(.system(size: 11, weight: .semibold, design: .monospaced))
                        .foregroundStyle(traceUDP ? EgressTheme.accentText : EgressTheme.secondaryText)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3)
                        .background(traceUDP ? EgressTheme.accentSoft : EgressTheme.bentoInsetSurface, in: Capsule())
                }
                .buttonStyle(.plain)
                Button {
                    Task { await appState.traceRoute(target: traceTarget, network: traceUDP ? "udp" : "tcp") }
                } label: {
                    if appState.tracingRoute {
                        ProgressView().controlSize(.small)
                    } else {
                        Text("诊断")
                    }
                }
                .secondaryGlassButton()
                .controlSize(.small)
                .disabled(!appState.connected || traceTarget.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || appState.tracingRoute)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .bentoCard(cornerRadius: 11)

            if let trace = appState.routeTraceResult {
                HStack(spacing: 7) {
                    Text(trace.dnsMode)
                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(EgressTheme.accentText)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(EgressTheme.accentSoft, in: Capsule())
                    Text(trace.matchedRule)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    Text("·")
                        .foregroundStyle(EgressTheme.tertiaryText)
                    Text(trace.chains.joined(separator: " › "))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.teal)
                        .lineLimit(1)
                        .truncationMode(.head)
                    if trace.supportUdp {
                        Text("UDP")
                            .font(.system(size: 10, weight: .semibold, design: .monospaced))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .padding(.horizontal, 5)
                            .padding(.vertical, 1.5)
                            .background(EgressTheme.bentoInsetSurface, in: Capsule())
                    }
                    Spacer(minLength: 4)
                    Button {
                        appState.clearRouteTrace()
                    } label: {
                        Image(systemName: "xmark")
                            .font(.system(size: 10, weight: .bold))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            }
        }
    }

    // MARK: - Custom Rules Section

    @ViewBuilder
    private var customRulesSection: some View {
        let items = filteredCustomRules
        if workspace.customRules.isEmpty {
            VStack(spacing: 14) {
                FeatureIcon(symbol: "list.bullet.rectangle", tone: EgressTheme.accent, size: 48)
                Text("还没有自定义规则")
                    .font(.system(size: 17, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                Text("添加域名、进程或 IP 规则可精准覆盖默认分流；也可以在「连接」页一键为正在访问的域名或应用添加规则。")
                    .font(.system(size: 13))
                    .foregroundStyle(EgressTheme.secondaryText)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 440)
                Button {
                    customDraft = CustomRuleDraft()
                } label: {
                    Label("添加第一条规则", systemImage: "plus")
                }
                .primaryGlassButton()
                .disabled(!appState.connected)
            }
            .padding(.vertical, 48)
            .padding(.horizontal, 24)
            .frame(maxWidth: .infinity)
            .bentoCard(cornerRadius: 14)
        } else if items.isEmpty {
            VStack(spacing: 10) {
                Text("没有匹配的自定义规则")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                Button("清除搜索") { searchText = "" }
                    .secondaryGlassButton()
                    .controlSize(.small)
            }
            .padding(.vertical, 36)
            .frame(maxWidth: .infinity)
            .bentoCard(cornerRadius: 14)
        } else {
            let canReorder = searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            VStack(spacing: 0) {
                HStack {
                    Text("自定义覆盖规则")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                    Spacer()
                    Text("已启用 \(workspace.summary.enabledCustomCount) / \(workspace.customRules.count) · 保存后自动热重载")
                        .font(.system(size: 12).monospacedDigit())
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)

                Rectangle().fill(EgressTheme.divider).frame(height: 1)

                LazyVStack(spacing: 0) {
                    let beforeIDs = workspace.customRules.filter { $0.placement != "after" }.map(\.id)
                    let afterIDs = workspace.customRules.filter { $0.placement == "after" }.map(\.id)

                    ForEach(Array(items.enumerated()), id: \.element.id) { idx, rule in
                        let siblings = rule.placement == "after" ? afterIDs : beforeIDs
                        let posInGroup = siblings.firstIndex(of: rule.id) ?? 0
                        customRuleRow(
                            rule: rule,
                            canMoveUp: canReorder && posInGroup > 0,
                            canMoveDown: canReorder && posInGroup < siblings.count - 1
                        )
                        if idx < items.count - 1 {
                            Rectangle()
                                .fill(EgressTheme.divider)
                                .frame(height: 1)
                                .padding(.leading, 16)
                        }
                    }
                }
            }
            .bentoCard(cornerRadius: 14)
        }
    }

    private func customRuleRow(rule: CustomRuleItem, canMoveUp: Bool, canMoveDown: Bool) -> some View {
        HStack(spacing: 12) {
            Toggle("", isOn: Binding(
                get: { rule.enabled },
                set: { next in Task { await appState.toggleCustomRule(id: rule.id, enabled: next) } }
            ))
            .toggleStyle(.egressSwitch(showsLabel: false))
            .disabled(!appState.connected)

            Text(rule.placement == "after" ? "后置" : "前置")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(rule.placement == "after" ? EgressTheme.secondaryText : EgressTheme.accentText)
                .padding(.horizontal, 8)
                .padding(.vertical, 3)
                .background(
                    rule.placement == "after" ? EgressTheme.bentoInsetSurface : EgressTheme.accentSoft,
                    in: Capsule()
                )
                .fixedSize()

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 7) {
                    Text(rule.type.isEmpty ? "RULE" : rule.type)
                        .font(.system(size: 11, weight: .semibold, design: .monospaced))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 5, style: .continuous))

                    Text(rule.payload.isEmpty ? rule.content : rule.payload)
                        .font(.system(size: 13.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                        .truncationMode(.middle)

                    if rule.noResolve {
                        Text("no-resolve")
                            .font(.system(size: 10.5, design: .monospaced))
                            .foregroundStyle(EgressTheme.tertiaryText)
                    }
                }
                if !rule.note.isEmpty {
                    Text(rule.note)
                        .font(.system(size: 12))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(1)
                }
            }

            Spacer(minLength: 8)

            policyChip(rule.policy)

            HStack(spacing: 4) {
                iconRowButton(symbol: "chevron.up", help: "上移", disabled: !canMoveUp || !appState.connected) {
                    Task { await appState.moveCustomRule(id: rule.id, direction: "up") }
                }
                iconRowButton(symbol: "chevron.down", help: "下移", disabled: !canMoveDown || !appState.connected) {
                    Task { await appState.moveCustomRule(id: rule.id, direction: "down") }
                }
                iconRowButton(symbol: "pencil", help: "编辑", disabled: !appState.connected) {
                    customDraft = CustomRuleDraft(
                        id: rule.id,
                        content: rule.content,
                        placement: rule.placement,
                        note: rule.note,
                        enabled: rule.enabled
                    )
                }
                iconRowButton(symbol: "trash", help: "删除", destructive: true, disabled: !appState.connected) {
                    pendingDeleteCustom = rule
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 11)
        .opacity(rule.enabled ? 1.0 : 0.52)
        .egressHover(cornerRadius: 0)
    }

    // MARK: - Rule-Sets Section

    @ViewBuilder
    private var ruleSetsSection: some View {
        let items = filteredRuleSets
        let canReorder = searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty

        VStack(spacing: 0) {
            HStack {
                Text("有序规则集")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                Spacer()
                Text("按从上到下顺序匹配 · 已启用 \(workspace.summary.enabledRuleSetCount) / \(workspace.ruleSets.count)")
                    .font(.system(size: 12).monospacedDigit())
                    .foregroundStyle(EgressTheme.tertiaryText)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)

            Rectangle().fill(EgressTheme.divider).frame(height: 1)

            if items.isEmpty {
                VStack(spacing: 10) {
                    Text(workspace.ruleSets.isEmpty ? "暂无规则集" : "没有匹配的规则集")
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                    if !searchText.isEmpty {
                        Button("清除搜索") { searchText = "" }
                            .secondaryGlassButton()
                            .controlSize(.small)
                    }
                }
                .padding(.vertical, 32)
                .frame(maxWidth: .infinity)
            } else {
                LazyVStack(spacing: 0) {
                    ForEach(Array(items.enumerated()), id: \.element.id) { visibleIdx, rs in
                        let realIndex = workspace.ruleSets.firstIndex(where: { $0.id == rs.id }) ?? visibleIdx
                        ruleSetRow(
                            rs: rs,
                            orderNumber: realIndex + 1,
                            canMoveUp: canReorder && realIndex > 0,
                            canMoveDown: canReorder && realIndex < workspace.ruleSets.count - 1
                        )
                        if visibleIdx < items.count - 1 {
                            Rectangle()
                                .fill(EgressTheme.divider)
                                .frame(height: 1)
                                .padding(.leading, 16)
                        }
                    }
                }
            }
        }
        .bentoCard(cornerRadius: 14)
    }

    private func ruleSetRow(rs: RuleSetItem, orderNumber: Int, canMoveUp: Bool, canMoveDown: Bool) -> some View {
        HStack(spacing: 12) {
            Text(String(format: "%02d", orderNumber))
                .font(.system(size: 12, weight: .semibold, design: .monospaced))
                .foregroundStyle(EgressTheme.tertiaryText)
                .frame(width: 22, alignment: .trailing)

            Toggle("", isOn: Binding(
                get: { rs.enabled },
                set: { next in Task { await appState.toggleRuleSet(id: rs.id, enabled: next) } }
            ))
            .toggleStyle(.egressSwitch(showsLabel: false))
            .disabled(!appState.connected)

            VStack(alignment: .leading, spacing: 2) {
                Text(rs.name)
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(EgressTheme.primaryText)
                    .lineLimit(1)
                Text("\(rs.sourceHost) · \(rs.behavior)/\(rs.format) · \(max(1, rs.interval / 3600))h")
                    .font(.system(size: 11.5, design: .monospaced))
                    .foregroundStyle(EgressTheme.tertiaryText)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }

            Spacer(minLength: 8)

            policyChip(rs.policy)

            HStack(spacing: 4) {
                iconRowButton(symbol: "chevron.up", help: "上移", disabled: !canMoveUp || !appState.connected) {
                    Task { await appState.moveRuleSet(id: rs.id, direction: "up") }
                }
                iconRowButton(symbol: "chevron.down", help: "下移", disabled: !canMoveDown || !appState.connected) {
                    Task { await appState.moveRuleSet(id: rs.id, direction: "down") }
                }
                iconRowButton(symbol: "pencil", help: "编辑", disabled: !appState.connected) {
                    setDraft = RuleSetDraft(
                        id: rs.id,
                        name: rs.name,
                        url: rs.url,
                        policy: rs.policy,
                        interval: rs.interval,
                        behavior: rs.behavior,
                        format: rs.format,
                        enabled: rs.enabled
                    )
                }
                iconRowButton(symbol: "trash", help: "删除", destructive: true, disabled: !appState.connected) {
                    pendingDeleteSet = rs
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
        .opacity(rs.enabled ? 1.0 : 0.52)
        .egressHover(cornerRadius: 0)
    }

    private var fallbackSection: some View {
        HStack(spacing: 12) {
            Image(systemName: "shield.lefthalf.filled")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(EgressTheme.secondaryText)
            Text("兜底规则")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(EgressTheme.primaryText)
            Spacer(minLength: 8)
            HStack(spacing: 8) {
                ForEach(workspace.fallbackRules, id: \.self) { rule in
                    Text(rule)
                        .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3.5)
                        .background(EgressTheme.bentoInsetSurface, in: Capsule())
                        .overlay { Capsule().strokeBorder(EgressTheme.border, lineWidth: 0.75) }
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
        .bentoCard(cornerRadius: 14)
    }

    private func policyChip(_ policy: String) -> some View {
        let isReject = policy == "REJECT" || policy == "REJECT-DROP" || policy.contains("拦截") || policy.contains("净化")
        let isDirect = policy == "DIRECT" || policy.contains("直连")
        let fg: Color = isReject ? EgressTheme.destructive : (isDirect ? EgressTheme.teal : EgressTheme.primaryText)
        let bg: Color = isReject ? EgressTheme.destructive.opacity(0.12) : (isDirect ? EgressTheme.teal.opacity(0.12) : EgressTheme.bentoInsetSurface)
        return Text(policy)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(fg)
            .padding(.horizontal, 9)
            .padding(.vertical, 4)
            .background(bg, in: Capsule())
            .lineLimit(1)
            .fixedSize()
    }

    private func iconRowButton(symbol: String, help: String, destructive: Bool = false, disabled: Bool = false, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(destructive ? EgressTheme.destructive : EgressTheme.secondaryText)
                .frame(width: 26, height: 26)
                .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        }
        .buttonStyle(.plain)
        .egressHover(cornerRadius: 6)
        .disabled(disabled)
        .opacity(disabled ? 0.30 : 1.0)
        .help(help)
    }
}

// MARK: - Custom Rule Editor Sheet

struct CustomRuleEditorSheet: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.dismiss) private var dismiss

    enum EditorMode: String, CaseIterable, Identifiable {
        case structured
        case raw
        var id: String { rawValue }
    }

    static let ruleTypes: [String] = [
        "DOMAIN-SUFFIX",
        "DOMAIN",
        "DOMAIN-KEYWORD",
        "DOMAIN-REGEX",
        "PROCESS-NAME",
        "IP-CIDR",
        "IP-CIDR6",
        "GEOIP",
        "DST-PORT"
    ]

    let draft: CustomRuleDraft

    @State private var mode: EditorMode = .structured
    @State private var ruleType: String = "DOMAIN-SUFFIX"
    @State private var payload: String = ""
    @State private var policy: String = "🎯 全球直连"
    @State private var noResolve: Bool = false
    @State private var rawContent: String = ""
    @State private var placement: String = "before"
    @State private var note: String = ""
    @State private var saving: Bool = false
    @State private var errorMessage: String?

    private var policyOptions: [EgressPickerOption<String>] {
        var list = appState.rulesWorkspace.availablePolicies
        if !list.contains(policy) && !policy.isEmpty {
            list.insert(policy, at: 0)
        }
        if list.isEmpty {
            list = ["🚀 节点选择", "🎯 全球直连", "🛑 全球拦截", "DIRECT", "REJECT"]
        }
        return list.map { EgressPickerOption($0, value: $0) }
    }

    private var supportsNoResolve: Bool {
        ruleType == "IP-CIDR" || ruleType == "IP-CIDR6" || ruleType == "SRC-IP-CIDR" || ruleType == "GEOIP"
    }

    private var compiledContent: String {
        if mode == .raw {
            return rawContent.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        let cleanPayload = payload.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanPayload.isEmpty else { return "" }
        var parts = [ruleType, cleanPayload, policy]
        if supportsNoResolve && noResolve {
            parts.append("no-resolve")
        }
        return parts.joined(separator: ",")
    }

    private var payloadPlaceholder: String {
        switch ruleType {
        case "DOMAIN-SUFFIX": return "例如 example.com"
        case "DOMAIN": return "例如 api.example.com"
        case "DOMAIN-KEYWORD": return "例如 openai"
        case "DOMAIN-REGEX": return "例如 ^.*\\.example\\.com$"
        case "PROCESS-NAME": return "例如 WeChat 或 curl"
        case "IP-CIDR": return "例如 192.168.1.0/24 或 1.1.1.1"
        case "IP-CIDR6": return "例如 2001:db8::/32"
        case "GEOIP": return "例如 CN / US / JP"
        case "DST-PORT": return "例如 443 或 8000-8080"
        default: return "输入匹配内容"
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text(draft.id == nil ? "添加自定义规则" : "编辑自定义规则")
                        .font(.system(size: 18, weight: .bold))
                        .foregroundStyle(EgressTheme.primaryText)
                    Text("保存后将自动校验并热重载至 Mihomo 内核")
                        .font(.system(size: 12.5))
                        .foregroundStyle(EgressTheme.secondaryText)
                }
                Spacer()
                EgressSegmentedControl(
                    title: "编辑模式",
                    selection: Binding(
                        get: { mode },
                        set: { next in switchMode(to: next) }
                    ),
                    options: [
                        .init("可视化", value: EditorMode.structured),
                        .init("表达式", value: EditorMode.raw)
                    ]
                )
                .controlSize(.small)
                .frame(width: 152)
            }

            if mode == .structured {
                VStack(alignment: .leading, spacing: 12) {
                    HStack(spacing: 12) {
                        VStack(alignment: .leading, spacing: 5) {
                            Text("匹配类型")
                                .font(.system(size: 12.5, weight: .medium))
                                .foregroundStyle(EgressTheme.secondaryText)
                            EgressMenuPicker(
                                title: "匹配类型",
                                selection: $ruleType,
                                options: Self.ruleTypes.map { EgressPickerOption($0, value: $0) }
                            )
                        }
                        .frame(width: 170)

                        VStack(alignment: .leading, spacing: 5) {
                            Text("目标策略")
                                .font(.system(size: 12.5, weight: .medium))
                                .foregroundStyle(EgressTheme.secondaryText)
                            EgressMenuPicker(
                                title: "目标策略",
                                selection: $policy,
                                options: policyOptions
                            )
                        }
                    }

                    VStack(alignment: .leading, spacing: 5) {
                        Text("匹配内容")
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(EgressTheme.secondaryText)
                        TextField(payloadPlaceholder, text: $payload)
                            .textFieldStyle(.plain)
                            .font(.system(size: 13.5, design: .monospaced))
                            .padding(.horizontal, 11)
                            .padding(.vertical, 8)
                            .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                            .overlay {
                                RoundedRectangle(cornerRadius: 9, style: .continuous)
                                    .strokeBorder(EgressTheme.controlBorder, lineWidth: 1)
                            }
                    }

                    if supportsNoResolve {
                        Toggle("跳过 DNS 解析 (no-resolve)", isOn: $noResolve)
                            .toggleStyle(.egressSwitch)
                            .font(.system(size: 13))
                            .foregroundStyle(EgressTheme.primaryText)
                    }
                }
            } else {
                VStack(alignment: .leading, spacing: 5) {
                    Text("Mihomo 规则表达式")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                    TextField("DOMAIN-SUFFIX,example.com,🎯 全球直连", text: $rawContent)
                        .textFieldStyle(.plain)
                        .font(.system(size: 13.5, design: .monospaced))
                        .padding(.horizontal, 11)
                        .padding(.vertical, 8)
                        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                        .overlay {
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .strokeBorder(EgressTheme.controlBorder, lineWidth: 1)
                        }
                }
            }

            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 5) {
                    Text("生效位置")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                    EgressSegmentedControl(
                        title: "生效位置",
                        selection: $placement,
                        options: [
                            .init("前置（优先规则集）", value: "before"),
                            .init("后置（规则集之后）", value: "after")
                        ]
                    )
                    .controlSize(.small)
                }
            }

            VStack(alignment: .leading, spacing: 5) {
                Text("备注（可选）")
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                TextField("例如 实验室服务直连", text: $note)
                    .textFieldStyle(.plain)
                    .font(.system(size: 13))
                    .padding(.horizontal, 11)
                    .padding(.vertical, 8)
                    .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .strokeBorder(EgressTheme.controlBorder, lineWidth: 1)
                    }
            }

            if !compiledContent.isEmpty {
                HStack(spacing: 8) {
                    Text("预览")
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(EgressTheme.tertiaryText)
                    Text(compiledContent)
                        .font(.system(size: 12, design: .monospaced))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 7)
                .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }

            if let errorMessage {
                HStack(spacing: 7) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .foregroundStyle(.orange)
                    Text(errorMessage)
                        .font(.system(size: 12.5))
                        .foregroundStyle(EgressTheme.primaryText)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            }

            HStack {
                Spacer()
                Button("取消") { dismiss() }
                    .secondaryGlassButton()
                    .keyboardShortcut(.cancelAction)
                Button(saving ? "应用中…" : "保存并生效") {
                    Task { await save() }
                }
                .primaryGlassButton()
                .disabled(saving || compiledContent.isEmpty)
                .keyboardShortcut(.defaultAction)
            }
        }
        .padding(22)
        .frame(width: 520)
        .background(EgressTheme.canvas)
        .onAppear { populateFromDraft() }
    }

    private func populateFromDraft() {
        placement = draft.placement.isEmpty ? "before" : draft.placement
        note = draft.note
        rawContent = draft.content
        if let first = appState.rulesWorkspace.availablePolicies.first {
            policy = first
        }
        let trimmed = draft.content.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        if !parseIntoStructured(trimmed) {
            mode = .raw
        }
    }

    @discardableResult
    private func parseIntoStructured(_ raw: String) -> Bool {
        let parts = raw.split(separator: ",", omittingEmptySubsequences: false).map {
            $0.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        guard parts.count >= 3 else { return false }
        let t = parts[0].uppercased()
        guard Self.ruleTypes.contains(t) else { return false }
        ruleType = t
        payload = parts[1]
        policy = parts[2]
        noResolve = parts.dropFirst(3).contains { $0.caseInsensitiveCompare("no-resolve") == .orderedSame }
        return true
    }

    private func switchMode(to next: EditorMode) {
        if next == .raw {
            if !compiledContent.isEmpty {
                rawContent = compiledContent
            }
        } else {
            _ = parseIntoStructured(rawContent)
        }
        mode = next
    }

    private func save() async {
        saving = true
        errorMessage = nil
        defer { saving = false }
        do {
            let finalContent = compiledContent
            if let existingID = draft.id {
                try await appState.updateCustomRule(
                    id: existingID,
                    content: finalContent,
                    placement: placement,
                    note: note,
                    enabled: draft.enabled
                )
            } else {
                try await appState.addCustomRule(
                    content: finalContent,
                    placement: placement,
                    note: note,
                    enabled: true
                )
            }
            dismiss()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}

// MARK: - Rule-Set Editor Sheet

struct RuleSetEditorSheet: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.dismiss) private var dismiss

    let draft: RuleSetDraft

    @State private var name: String = ""
    @State private var url: String = ""
    @State private var policy: String = "🚀 节点选择"
    @State private var intervalHours: Int = 24
    @State private var behavior: String = "classical"
    @State private var format: String = "text"
    @State private var saving: Bool = false
    @State private var errorMessage: String?

    private var policyOptions: [EgressPickerOption<String>] {
        var list = appState.rulesWorkspace.availablePolicies
        if !list.contains(policy) && !policy.isEmpty {
            list.insert(policy, at: 0)
        }
        if list.isEmpty {
            list = ["🚀 节点选择", "🎯 全球直连", "🛑 全球拦截", "DIRECT", "REJECT"]
        }
        return list.map { EgressPickerOption($0, value: $0) }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            VStack(alignment: .leading, spacing: 2) {
                Text(draft.id == nil ? "添加远程规则集" : "编辑规则集")
                    .font(.system(size: 18, weight: .bold))
                    .foregroundStyle(EgressTheme.primaryText)
                Text("通过 HTTP(S) 订阅远程 Clash/Mihomo 规则列表，保存后自动热重载")
                    .font(.system(size: 12.5))
                    .foregroundStyle(EgressTheme.secondaryText)
            }

            VStack(alignment: .leading, spacing: 5) {
                Text("名称")
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                TextField("例如 公司内网规则", text: $name)
                    .textFieldStyle(.plain)
                    .font(.system(size: 13.5))
                    .padding(.horizontal, 11)
                    .padding(.vertical, 8)
                    .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .strokeBorder(EgressTheme.controlBorder, lineWidth: 1)
                    }
            }

            VStack(alignment: .leading, spacing: 5) {
                Text("远程地址")
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                TextField("https://example.com/rules.list", text: $url)
                    .textFieldStyle(.plain)
                    .font(.system(size: 13, design: .monospaced))
                    .padding(.horizontal, 11)
                    .padding(.vertical, 8)
                    .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .strokeBorder(EgressTheme.controlBorder, lineWidth: 1)
                    }
            }

            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 5) {
                    Text("目标策略")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                    EgressMenuPicker(title: "目标策略", selection: $policy, options: policyOptions)
                }

                VStack(alignment: .leading, spacing: 5) {
                    Text("更新周期（小时）")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                    EgressMenuPicker(
                        title: "更新周期",
                        selection: $intervalHours,
                        options: [
                            .init("1 小时", value: 1),
                            .init("6 小时", value: 6),
                            .init("12 小时", value: 12),
                            .init("24 小时", value: 24),
                            .init("72 小时", value: 72)
                        ]
                    )
                }
                .frame(width: 140)
            }

            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 5) {
                    Text("内容类型 (behavior)")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                    EgressMenuPicker(
                        title: "内容类型",
                        selection: $behavior,
                        options: [
                            .init("classical", value: "classical"),
                            .init("domain", value: "domain"),
                            .init("ipcidr", value: "ipcidr")
                        ]
                    )
                }
                VStack(alignment: .leading, spacing: 5) {
                    Text("文件格式 (format)")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                    EgressMenuPicker(
                        title: "文件格式",
                        selection: $format,
                        options: [
                            .init("text", value: "text"),
                            .init("yaml", value: "yaml"),
                            .init("mrs", value: "mrs")
                        ]
                    )
                }
            }

            if format == "mrs" && behavior == "classical" {
                Text("MRS 格式不支持 classical 类型，请将内容类型切换为 domain 或 ipcidr。")
                    .font(.system(size: 12))
                    .foregroundStyle(.orange)
            }

            if let errorMessage {
                HStack(spacing: 7) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .foregroundStyle(.orange)
                    Text(errorMessage)
                        .font(.system(size: 12.5))
                        .foregroundStyle(EgressTheme.primaryText)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            }

            HStack {
                Spacer()
                Button("取消") { dismiss() }
                    .secondaryGlassButton()
                    .keyboardShortcut(.cancelAction)
                Button(saving ? "应用中…" : "保存并生效") {
                    Task { await save() }
                }
                .primaryGlassButton()
                .disabled(
                    saving
                        || name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                        || url.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                        || (format == "mrs" && behavior == "classical")
                )
                .keyboardShortcut(.defaultAction)
            }
        }
        .padding(22)
        .frame(width: 520)
        .background(EgressTheme.canvas)
        .onAppear {
            name = draft.name
            url = draft.url
            policy = draft.policy.isEmpty ? (appState.rulesWorkspace.availablePolicies.first ?? "🚀 节点选择") : draft.policy
            intervalHours = max(1, draft.interval / 3600)
            behavior = draft.behavior.isEmpty ? "classical" : draft.behavior
            format = draft.format.isEmpty ? "text" : draft.format
        }
    }

    private func save() async {
        saving = true
        errorMessage = nil
        defer { saving = false }
        do {
            let secs = max(300, intervalHours * 3600)
            if let existingID = draft.id {
                try await appState.updateRuleSet(
                    id: existingID,
                    name: name,
                    url: url,
                    policy: policy,
                    interval: secs,
                    behavior: behavior,
                    format: format,
                    enabled: draft.enabled
                )
            } else {
                try await appState.addRuleSet(
                    name: name,
                    url: url,
                    policy: policy,
                    interval: secs,
                    behavior: behavior,
                    format: format
                )
            }
            dismiss()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
