import SwiftUI

struct RulesTabView: View {
    @EnvironmentObject private var appState: IOSAppState
    @State private var segment = 0 // 0 = 自定义规则, 1 = 规则集
    @State private var showAddRuleSheet = false
    @State private var ruleContent = ""
    @State private var rulePlacement = "prepend"
    @State private var ruleNote = ""
    @State private var refreshingSets = false

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                Picker("类型", selection: $segment) {
                    Text("自定义规则 (\(appState.rulesWorkspace.customRules.count))").tag(0)
                    Text("规则集 (\(appState.rulesWorkspace.ruleSets.count))").tag(1)
                }
                .pickerStyle(.segmented)
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(IOSTheme.pageBackground)

                if segment == 0 {
                    customRulesList
                } else {
                    ruleSetsList
                }
            }
            .background(IOSTheme.pageBackground)
            .navigationTitle("规则管理")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    if segment == 0 {
                        Button {
                            ruleContent = ""
                            ruleNote = ""
                            showAddRuleSheet = true
                        } label: {
                            Image(systemName: "plus")
                        }
                    } else {
                        Button {
                            Task {
                                refreshingSets = true
                                await appState.refreshRuleSets()
                                refreshingSets = false
                            }
                        } label: {
                            if refreshingSets {
                                ProgressView().scaleEffect(0.75)
                            } else {
                                Image(systemName: "arrow.clockwise")
                            }
                        }
                    }
                }
            }
            .sheet(isPresented: $showAddRuleSheet) { addRuleSheet }
        }
    }

    private var customRulesList: some View {
        List {
            if appState.rulesWorkspace.customRules.isEmpty {
                Text("暂无自定义规则，点击右上角「+」添加（如 DOMAIN-SUFFIX,openai.com,🇺🇸 美国）。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                ForEach(appState.rulesWorkspace.customRules) { rule in
                    HStack(spacing: 10) {
                        Toggle("", isOn: Binding(
                            get: { rule.enabled },
                            set: { _ in Task { await appState.toggleCustomRule(rule) } }
                        ))
                        .labelsHidden()
                        .tint(IOSTheme.accent)

                        VStack(alignment: .leading, spacing: 3) {
                            Text(rule.content)
                                .font(.caption.monospaced())
                                .lineLimit(2)
                            HStack(spacing: 6) {
                                StatusPill(text: rule.placement == "prepend" ? "置顶优先" : "兜底之前", tint: .secondary)
                                if !rule.note.isEmpty {
                                    Text(rule.note)
                                        .font(.caption2)
                                        .foregroundStyle(.secondary)
                                        .lineLimit(1)
                                }
                            }
                        }
                    }
                    .swipeActions(edge: .trailing) {
                        Button(role: .destructive) {
                            Task { await appState.deleteCustomRule(id: rule.id) }
                        } label: {
                            Label("删除", systemImage: "trash")
                        }
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
    }

    private var ruleSetsList: some View {
        List {
            ForEach(appState.rulesWorkspace.ruleSets) { item in
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Toggle(item.name, isOn: Binding(
                            get: { item.enabled },
                            set: { _ in Task { await appState.toggleRuleSet(item) } }
                        ))
                        .font(.subheadline.weight(.medium))
                        .tint(IOSTheme.accent)
                    }
                    HStack {
                        Text("\(item.format.uppercased()) · \(item.behavior)")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                        Spacer()
                        Menu {
                            ForEach(appState.rulesWorkspace.availablePolicies, id: \.self) { policy in
                                Button(policy) {
                                    Task { await appState.updateRuleSetPolicy(item, policy: policy) }
                                }
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Text(item.policy)
                                Image(systemName: "chevron.up.chevron.down")
                                    .font(.caption2)
                            }
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(IOSTheme.accent)
                        }
                    }
                }
                .padding(.vertical, 2)
            }
        }
        .listStyle(.insetGrouped)
    }

    private var addRuleSheet: some View {
        NavigationStack {
            Form {
                Section("规则表达式") {
                    TextField("DOMAIN-SUFFIX,example.com,DIRECT", text: $ruleContent)
                        .font(.callout.monospaced())
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    Picker("生效位置", selection: $rulePlacement) {
                        Text("最高优先级（置顶）").tag("prepend")
                        Text("规则集之后、兜底之前").tag("before_fallback")
                    }
                    TextField("备注（可选）", text: $ruleNote)
                }
            }
            .navigationTitle("新增自定义规则")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { showAddRuleSheet = false }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("保存") {
                        Task {
                            let ok = await appState.addCustomRule(
                                content: ruleContent.trimmingCharacters(in: .whitespacesAndNewlines),
                                placement: rulePlacement,
                                note: ruleNote.trimmingCharacters(in: .whitespacesAndNewlines)
                            )
                            if ok { showAddRuleSheet = false }
                        }
                    }
                    .disabled(ruleContent.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
        }
    }
}
