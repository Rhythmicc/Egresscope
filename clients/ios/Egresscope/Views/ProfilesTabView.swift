import SwiftUI

struct ProfilesTabView: View {
    @EnvironmentObject private var appState: IOSAppState
    @State private var showAddURLSheet = false
    @State private var showAddYAMLSheet = false
    @State private var newName = ""
    @State private var newURL = ""
    @State private var newYAML = ""
    @State private var submitting = false

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 10) {
                    HStack(spacing: 10) {
                        Button {
                            newName = ""
                            newURL = ""
                            showAddURLSheet = true
                        } label: {
                            Label("添加订阅链接", systemImage: "link.badge.plus")
                                .font(.subheadline.weight(.semibold))
                                .frame(maxWidth: .infinity)
                                .padding(.vertical, 11)
                                .background(IOSTheme.accent, in: RoundedRectangle(cornerRadius: 12))
                                .foregroundStyle(.white)
                        }

                        Button {
                            newName = ""
                            newYAML = ""
                            showAddYAMLSheet = true
                        } label: {
                            Label("导入 YAML", systemImage: "doc.badge.plus")
                                .font(.subheadline.weight(.semibold))
                                .padding(.horizontal, 14)
                                .padding(.vertical, 11)
                                .background(IOSTheme.cardBackground, in: RoundedRectangle(cornerRadius: 12))
                                .foregroundStyle(.primary)
                        }
                    }

                    if appState.profiles.isEmpty {
                        IOSCard(padding: 20) {
                            VStack(spacing: 8) {
                                Image(systemName: "tray")
                                    .font(.title2)
                                    .foregroundStyle(.secondary)
                                Text("尚未导入订阅配置")
                                    .font(.subheadline.weight(.semibold))
                                Text("点击上方「添加订阅链接」粘贴 Clash / Mihomo 订阅地址，或直接导入本地 YAML。")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .multilineTextAlignment(.center)
                            }
                            .frame(maxWidth: .infinity)
                        }
                    } else {
                        if appState.activeProfiles.count >= 2 {
                            hybridPoolCard
                        }
                        ForEach(appState.profiles) { profile in
                            profileCard(profile)
                        }
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
            }
            .background(IOSTheme.pageBackground)
            .navigationTitle("订阅管理")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        Task { await appState.refreshProfiles() }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                    }
                }
            }
            .sheet(isPresented: $showAddURLSheet) { addURLSheet }
            .sheet(isPresented: $showAddYAMLSheet) { addYAMLSheet }
        }
    }

    private var hybridPoolCard: some View {
        let activeList = appState.activeProfiles
        let totalNodes = activeList.reduce(0) { $0 + $1.nodeCount }
        return IOSCard(padding: 12) {
            VStack(alignment: .leading, spacing: 4) {
                HStack {
                    Label("混合节点池", systemImage: "square.stack.3d.up.fill")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(IOSTheme.accent)
                    Spacer()
                    StatusPill(text: "\(activeList.count) 个订阅 · \(totalNodes) 节点", tint: IOSTheme.green)
                }
                Text("已合并：\(activeList.map(\.name).joined(separator: " + "))")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }
        }
    }

    private func profileCard(_ profile: Profile) -> some View {
        let active = appState.isProfileActive(profile.id)
        let isHybrid = appState.activeProfiles.count >= 2
        return IOSCard(padding: 14) {
            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 6) {
                            Text(profile.name)
                                .font(.subheadline.weight(.semibold))
                            if active {
                                StatusPill(text: isHybrid ? "节点池中" : "当前使用", tint: IOSTheme.accent)
                            }
                        }
                        Text("\(profile.nodeCount) 个节点 · 更新于 \(profile.updatedAt.formatted(date: .abbreviated, time: .shortened))")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Toggle("参与节点池", isOn: Binding(
                        get: { active },
                        set: { next in Task { await appState.toggleProfile(id: profile.id, enabled: next) } }
                    ))
                    .labelsHidden()
                }

                if profile.total > 0 {
                    let ratio = min(1.0, max(0.0, Double(profile.usedBytes) / Double(profile.total)))
                    VStack(alignment: .leading, spacing: 4) {
                        ProgressView(value: ratio)
                            .tint(ratio > 0.85 ? IOSTheme.red : IOSTheme.accent)
                        HStack {
                            Text("已用 \(ByteFormat.bytes(profile.usedBytes)) / \(ByteFormat.bytes(profile.total))")
                            Spacer()
                            if profile.expire > 0 {
                                Text("到期 \(Date(timeIntervalSince1970: TimeInterval(profile.expire)).formatted(date: .abbreviated, time: .omitted))")
                            }
                        }
                        .font(.caption2.monospacedDigit())
                        .foregroundStyle(.secondary)
                    }
                }

                HStack(spacing: 10) {
                    if !profile.isLocalYAML && !profile.url.isEmpty {
                        Button("刷新订阅") {
                            Task { await appState.updateProfile(id: profile.id) }
                        }
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.primary)
                    }
                    Spacer()
                    Button("删除") {
                        Task { await appState.deleteProfile(id: profile.id) }
                    }
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(IOSTheme.red)
                }
                .padding(.top, 2)
            }
        }
    }

    private var addURLSheet: some View {
        NavigationStack {
            Form {
                Section("订阅信息") {
                    TextField("名称（如：主力机场）", text: $newName)
                    TextField("https://...", text: $newURL)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }
            }
            .navigationTitle("添加订阅链接")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { showAddURLSheet = false }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(submitting ? "导入中…" : "导入") {
                        Task {
                            submitting = true
                            let name = newName.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? "新建订阅" : newName.trimmingCharacters(in: .whitespacesAndNewlines)
                            let ok = await appState.addProfile(name: name, url: newURL.trimmingCharacters(in: .whitespacesAndNewlines))
                            submitting = false
                            if ok { showAddURLSheet = false }
                        }
                    }
                    .disabled(submitting || newURL.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
        }
    }

    private var addYAMLSheet: some View {
        NavigationStack {
            Form {
                Section("配置名称") {
                    TextField("名称（如：自建配置）", text: $newName)
                }
                Section("YAML 内容") {
                    TextEditor(text: $newYAML)
                        .font(.caption.monospaced())
                        .frame(minHeight: 240)
                }
            }
            .navigationTitle("导入本地 YAML")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { showAddYAMLSheet = false }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(submitting ? "导入中…" : "导入") {
                        Task {
                            submitting = true
                            let name = newName.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? "本地 YAML" : newName.trimmingCharacters(in: .whitespacesAndNewlines)
                            let ok = await appState.addLocalYAMLProfile(name: name, yaml: newYAML)
                            submitting = false
                            if ok { showAddYAMLSheet = false }
                        }
                    }
                    .disabled(submitting || newYAML.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
        }
    }
}
