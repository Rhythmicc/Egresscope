import AppKit
import SwiftUI
import UniformTypeIdentifiers

struct ProfilesView: View {
    @EnvironmentObject private var appState: AppState
    @State private var deleting: Profile?
    @State private var editing: Profile?
    let addProfile: (ProfileSource) -> Void

    var body: some View {
        Group {
            if appState.profiles.isEmpty {
                WorkspaceEmptyState(
                    title: "暂无配置",
                    symbol: "tray"
                ) {
                    GlassCluster(spacing: 10) {
                        Button("导入订阅链接") { addProfile(.subscription) }
                            .primaryGlassButton()
                        Button("导入本地 YAML") { addProfile(.localYAML) }
                            .secondaryGlassButton()
                    }
                    .controlSize(.large)
                }
            } else {
                ScrollView {
                    LazyVStack(spacing: 12) {
                        if appState.activeProfiles.count >= 2 {
                            hybridPoolBanner
                        }
                        ForEach(appState.profiles) { profile in
                            profileRow(profile)
                        }
                    }
                    .padding(.top, 6)
                    .frame(maxWidth: EgressTheme.contentWidth)
                    .padding(.horizontal, EgressTheme.inset)
                    .padding(.bottom, EgressTheme.inset)
                    .frame(maxWidth: .infinity)
                }
                .egressScrollEdgeEffect()
            }
        }
        .sheet(item: $editing) { profile in
            ProfileEditSheet(profile: profile)
                .environmentObject(appState)
                .environmentObject(appState.telemetry)
        }
        .alert("删除配置？", isPresented: Binding(
            get: { deleting != nil },
            set: { if !$0 { deleting = nil } }
        ), presenting: deleting) { target in
            Button("删除", role: .destructive) { Task { await appState.deleteProfile(target) } }
            Button("取消", role: .cancel) {}
        } message: { target in
            Text("将从本机删除「\(target.name)」及其私有配置文件。")
        }
    }

    private var hybridPoolBanner: some View {
        let activeList = appState.activeProfiles
        let totalNodes = activeList.reduce(0) { $0 + $1.nodeCount }
        return WorkspaceCard(inset: 16, radius: 18) {
            VStack(alignment: .leading, spacing: 8) {
                HStack(spacing: 10) {
                    FeatureIcon(symbol: "square.stack.3d.up.fill", tone: EgressTheme.accent, size: 32)
                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 8) {
                            Text("混合节点池")
                                .font(.system(size: 15, weight: .semibold, design: .rounded))
                                .foregroundStyle(EgressTheme.primaryText)
                            StatusPill(label: "\(activeList.count) 个订阅 · \(totalNodes) 节点", symbol: "checkmark.circle.fill", tone: .green)
                        }
                        Text("节点已自动添加 [订阅名] 前缀并按地区汇入智能 / 最佳 / 均衡策略组")
                            .font(.system(size: 12.5))
                            .foregroundStyle(EgressTheme.secondaryText)
                    }
                    Spacer()
                }
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(activeList) { prof in
                            Text("\(prof.name) · \(prof.nodeCount)")
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(EgressTheme.primaryText)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 4)
                                .background(EgressTheme.bentoInsetSurface, in: Capsule())
                        }
                    }
                }
            }
        }
    }

    private func profileRow(_ profile: Profile) -> some View {
        let active = appState.isProfileActive(profile.id)
        let isHybrid = appState.activeProfiles.count >= 2
        return WorkspaceCard(inset: 20, radius: 20) {
            VStack(alignment: .leading, spacing: 12) {
                HStack(spacing: 12) {
                    FeatureIcon(
                        symbol: profile.isLocalYAML ? ProfileSource.localYAML.symbol : ProfileSource.subscription.symbol,
                        tone: profile.isLocalYAML ? EgressTheme.teal : EgressTheme.accent,
                        size: 40
                    )
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 8) {
                            Text(profile.name)
                                .font(.system(size: 18, weight: .semibold, design: .rounded))
                                .foregroundStyle(EgressTheme.primaryText)
                                .lineLimit(1)
                            if active {
                                StatusPill(label: isHybrid ? "节点池中" : "使用中", symbol: "checkmark", tone: .green)
                            }
                            if profile.isLocalYAML {
                                StatusPill(label: "本地 YAML", symbol: "doc.text", tone: EgressTheme.teal)
                            }
                        }
                        Text(description(for: profile))
                            .font(.system(size: 14))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .lineLimit(1)
                    }
                    Spacer(minLength: 8)

                    GlassCluster(spacing: 8) {
                        Toggle("参与节点池", isOn: Binding(
                            get: { active },
                            set: { next in Task { await appState.setProfileEnabled(profile, enabled: next) } }
                        ))
                        .toggleStyle(.egressSwitch(showsLabel: false))
                        .help(active ? "移出混合节点池" : "加入混合节点池")
                        if !profile.isLocalYAML {
                            Button {
                                Task { await appState.updateProfile(profile) }
                            } label: {
                                Label("刷新", systemImage: "arrow.clockwise")
                            }
                            .secondaryGlassButton()
                            .controlSize(.regular)
                            .help("刷新订阅")
                        }
                        Button {
                            editing = profile
                        } label: {
                            Label("编辑", systemImage: "pencil")
                        }
                        .secondaryGlassButton()
                        .controlSize(.regular)
                        .help("编辑配置")
                        Button {
                            deleting = profile
                        } label: {
                            Image(systemName: "trash")
                                .accessibilityLabel("删除配置")
                        }
                        .secondaryGlassButton(destructive: true)
                        .controlSize(.regular)
                        .help("删除配置")
                    }
                }

                if profile.total > 0 {
                    let ratio = min(1.0, max(0.0, Double(profile.usedBytes) / Double(profile.total)))
                    let tint = quotaTint(for: ratio)
                    ProgressView(value: ratio) {
                        HStack(spacing: 8) {
                            Text("已用 \(ByteFormat.bytes(profile.usedBytes)) / \(ByteFormat.bytes(profile.total))")
                                .font(.system(size: 13).monospacedDigit())
                                .foregroundStyle(EgressTheme.secondaryText)
                            if profile.expire > 0 {
                                let date = Date(timeIntervalSince1970: TimeInterval(profile.expire))
                                Text("· 到期 \(date.formatted(date: .abbreviated, time: .omitted))")
                                    .font(.system(size: 13))
                                    .foregroundStyle(EgressTheme.secondaryText)
                            }
                            Spacer()
                            Text("\(Int((ratio * 100).rounded()))%")
                                .font(.system(size: 13, weight: .semibold).monospacedDigit())
                                .foregroundStyle(ratio >= 0.75 ? tint : EgressTheme.secondaryText)
                        }
                    }
                    .progressViewStyle(.egressLinear(tint: tint))
                }
            }
        }
    }

    private func quotaTint(for ratio: Double) -> Color {
        if ratio >= 0.90 { return EgressTheme.destructive }
        if ratio >= 0.75 { return .orange }
        return EgressTheme.accent
    }

    private func description(for profile: Profile) -> String {
        let updated = profile.updatedAt.formatted(.relative(presentation: .named))
        if profile.isLocalYAML {
            return "本地 YAML · \(profile.nodeCount) 个节点 · \(updated)"
        }
        return "\(profile.nodeCount) 个节点 · \(updated)"
    }
}

struct ProfileImportSheet: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback
    @Environment(\.egressIsOffscreenPreview) private var isOffscreenPreview
    @FocusState private var focus: Field?
    @State private var source: ProfileSource
    @State private var name = ""
    @State private var url = ""
    @State private var yamlText = ""
    @State private var selectedFileName = ""
    @State private var dropTargeted = false
    @State private var error: String?
    @State private var saving = false

    private enum Field { case url, yaml, name }

    init(initialSource: ProfileSource) {
        _source = State(initialValue: initialSource)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(spacing: 12) {
                FeatureIcon(
                    symbol: source.symbol,
                    tone: source == .localYAML ? EgressTheme.teal : EgressTheme.accent,
                    size: 44
                )
                SectionHeading(
                    title: source == .localYAML ? "导入本地 YAML" : "导入订阅链接"
                )
            }

            EgressSegmentedControl(
                title: "配置来源",
                selection: $source,
                options: ProfileSource.allCases.map { EgressPickerOption($0.title, value: $0) }
            )
            .onChange(of: source) { _, next in
                error = nil
                focus = next == .localYAML ? .yaml : .url
            }

            if source == .localYAML {
                VStack(alignment: .leading, spacing: 8) {
                    HStack {
                        Text("YAML 内容")
                            .font(.subheadline.weight(.medium))
                            .foregroundStyle(EgressTheme.primaryText)
                        Spacer()
                        Button {
                            pickYAMLFile()
                        } label: {
                            Label(selectedFileName.isEmpty ? "选择文件" : selectedFileName, systemImage: "doc.badge.plus")
                        }
                        .secondaryGlassButton()
                        .controlSize(.small)
                    }

                    TextEditor(text: $yamlText)
                        .font(.system(.caption, design: .monospaced))
                        .foregroundStyle(EgressTheme.primaryText)
                        .scrollContentBackground(.hidden)
                        .padding(8)
                        .frame(height: 132)
                        .background(EgressTheme.elevatedSurface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        .overlay {
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .strokeBorder(dropTargeted || focus == .yaml ? EgressTheme.accent : EgressTheme.controlBorder, lineWidth: (dropTargeted || focus == .yaml) ? 1.5 : 1)
                        }
                        .focused($focus, equals: .yaml)
                        .onDrop(of: [.fileURL], isTargeted: $dropTargeted) { providers in
                            handleFileDrop(providers)
                        }
                }
            } else {
                field("订阅链接") {
                    TextField("https://...", text: $url)
                        .textFieldStyle(.plain)
                        .foregroundStyle(EgressTheme.primaryText)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 8)
                        .background(EgressTheme.elevatedSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                        .overlay {
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .strokeBorder(focus == .url ? EgressTheme.accent : EgressTheme.controlBorder, lineWidth: focus == .url ? 1.5 : 1)
                        }
                        .focused($focus, equals: .url)
                }
            }

            field("名称") {
                TextField(source == .localYAML ? "本地配置" : "订阅名称", text: $name)
                    .textFieldStyle(.plain)
                    .foregroundStyle(EgressTheme.primaryText)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(EgressTheme.elevatedSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .strokeBorder(focus == .name ? EgressTheme.accent : EgressTheme.controlBorder, lineWidth: focus == .name ? 1.5 : 1)
                    }
                    .focused($focus, equals: .name)
            }

            if let error {
                Label(error, systemImage: "exclamationmark.circle.fill")
                    .foregroundStyle(EgressTheme.destructive)
                    .font(.subheadline)
                    .fixedSize(horizontal: false, vertical: true)
            }

            HStack(spacing: 10) {
                Spacer()
                if saving {
                    ProgressView().controlSize(.small).accessibilityLabel("正在保存")
                }
                GlassCluster(spacing: 10) {
                    Button("取消") {
                        dismiss()
                    }
                    .secondaryGlassButton()
                    .keyboardShortcut(.cancelAction)
                    .disabled(saving)

                    Button("导入并启用") {
                        Task { await save() }
                    }
                    .primaryGlassButton()
                    .keyboardShortcut(.defaultAction)
                    .disabled(saving || !valid)
                }
            }
            .padding(.top, 4)
        }
        .controlSize(.large)
        .padding(24)
        .frame(width: 540)
        .background {
            let forceAmbient = reduceTransparency || forceSolidFallback || isOffscreenPreview
            if #available(macOS 26.0, *), !forceAmbient {
                Color.clear
            } else {
                AmbientCanvasBackground()
            }
        }
        .interactiveDismissDisabled(saving)
        .onAppear { focus = source == .localYAML ? .yaml : .url }
    }

    private var valid: Bool {
        if source == .localYAML {
            return !yamlText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        }
        let value = URLComponents(string: url.trimmingCharacters(in: .whitespacesAndNewlines))
        return ["http", "https"].contains(value?.scheme?.lowercased() ?? "") && value?.host?.isEmpty == false
    }

    private func field<Content: View>(_ label: String, @ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(label)
                .font(.subheadline.weight(.medium))
                .foregroundStyle(EgressTheme.primaryText)
            content().labelsHidden().accessibilityLabel(label)
        }
    }

    private func pickYAMLFile() {
        NSApp.activate(ignoringOtherApps: true)
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [.yaml, .plainText]
        panel.allowsMultipleSelection = false
        panel.canChooseDirectories = false
        panel.message = "选择 Clash / Mihomo YAML 配置文件"
        if panel.runModal() == .OK, let fileURL = panel.url {
            loadYAMLFile(from: fileURL)
        }
    }

    private func handleFileDrop(_ providers: [NSItemProvider]) -> Bool {
        guard let provider = providers.first(where: { $0.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) }) else {
            return false
        }
        provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, _ in
            guard let data = item as? Data,
                  let fileURL = URL(dataRepresentation: data, relativeTo: nil) else { return }
            Task { @MainActor in
                loadYAMLFile(from: fileURL)
            }
        }
        return true
    }

    private func loadYAMLFile(from fileURL: URL) {
        do {
            yamlText = try String(contentsOf: fileURL, encoding: .utf8)
            selectedFileName = fileURL.lastPathComponent
            if name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                name = fileURL.deletingPathExtension().lastPathComponent
            }
            error = nil
        } catch {
            self.error = "无法读取 YAML 文件：\(error.localizedDescription)"
        }
    }

    private func save() async {
        guard !saving, valid else { return }
        saving = true
        error = nil
        defer { saving = false }
        do {
            if source == .localYAML {
                try await appState.importLocalYAML(name: name, yaml: yamlText, kind: "local_yaml")
            } else {
                try await appState.importProfile(name: name, url: url, kind: "subscription")
            }
            dismiss()
        } catch {
            self.error = error.localizedDescription
        }
    }
}

struct ProfileEditSheet: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback
    @Environment(\.egressIsOffscreenPreview) private var isOffscreenPreview
    @FocusState private var focus: Field?
    @State private var name: String
    @State private var url = ""
    @State private var yamlText = ""
    @State private var tailscaleUpstream: String
    @State private var selectedFileName = ""
    @State private var dropTargeted = false
    @State private var error: String?
    @State private var saving = false

    let profile: Profile

    private enum Field { case name, url, yaml }

    init(profile: Profile) {
        self.profile = profile
        _name = State(initialValue: profile.name)
        _tailscaleUpstream = State(initialValue: profile.tailscaleUpstream)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(spacing: 12) {
                FeatureIcon(
                    symbol: profile.isLocalYAML ? ProfileSource.localYAML.symbol : ProfileSource.subscription.symbol,
                    tone: profile.isLocalYAML ? EgressTheme.teal : EgressTheme.accent,
                    size: 44
                )
                SectionHeading(
                    title: profile.isLocalYAML ? "编辑本地配置" : "编辑订阅"
                )
            }

            field("名称") {
                TextField(profile.isLocalYAML ? "本地配置" : "订阅名称", text: $name)
                    .textFieldStyle(.plain)
                    .foregroundStyle(EgressTheme.primaryText)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(EgressTheme.elevatedSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .strokeBorder(focus == .name ? EgressTheme.accent : EgressTheme.controlBorder, lineWidth: focus == .name ? 1.5 : 1)
                    }
                    .focused($focus, equals: .name)
            }

            if profile.isLocalYAML {
                VStack(alignment: .leading, spacing: 8) {
                    HStack {
                        Text("替换 YAML")
                            .font(.subheadline.weight(.medium))
                            .foregroundStyle(EgressTheme.primaryText)
                        Spacer()
                        Button {
                            pickYAMLFile()
                        } label: {
                            Label(selectedFileName.isEmpty ? "选择文件" : selectedFileName, systemImage: "doc.badge.plus")
                        }
                        .secondaryGlassButton()
                        .controlSize(.small)
                    }

                    ZStack(alignment: .topLeading) {
                        TextEditor(text: $yamlText)
                            .font(.system(.caption, design: .monospaced))
                            .foregroundStyle(EgressTheme.primaryText)
                            .scrollContentBackground(.hidden)
                            .padding(8)
                            .frame(height: 132)
                            .focused($focus, equals: .yaml)

                        if yamlText.isEmpty {
                            Text("留空则保持原配置不变")
                                .font(.system(.caption, design: .monospaced))
                                .foregroundStyle(EgressTheme.tertiaryText)
                                .padding(.horizontal, 13)
                                .padding(.vertical, 10)
                                .allowsHitTesting(false)
                        }
                    }
                    .background(EgressTheme.elevatedSurface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .strokeBorder(dropTargeted || focus == .yaml ? EgressTheme.accent : EgressTheme.controlBorder, lineWidth: (dropTargeted || focus == .yaml) ? 1.5 : 1)
                    }
                    .onDrop(of: [.fileURL], isTargeted: $dropTargeted) { providers in
                        handleFileDrop(providers)
                    }
                }
            } else {
                field("订阅链接") {
                    TextField("留空则保持原订阅链接不变", text: $url)
                        .textFieldStyle(.plain)
                        .foregroundStyle(EgressTheme.primaryText)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 8)
                        .background(EgressTheme.elevatedSurface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                        .overlay {
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .strokeBorder(focus == .url ? EgressTheme.accent : EgressTheme.controlBorder, lineWidth: focus == .url ? 1.5 : 1)
                        }
                        .focused($focus, equals: .url)
                }
            }

            field("Tailscale 上游") {
                EgressMenuPicker(
                    title: "Tailscale 上游",
                    selection: $tailscaleUpstream,
                    options: TailscaleUpstreamHelper.options(for: appState, includeInherit: true)
                )
            }

            if let error {
                Label(error, systemImage: "exclamationmark.circle.fill")
                    .foregroundStyle(EgressTheme.destructive)
                    .font(.subheadline)
                    .fixedSize(horizontal: false, vertical: true)
            }

            HStack(spacing: 10) {
                Spacer()
                if saving {
                    ProgressView().controlSize(.small).accessibilityLabel("正在保存")
                }
                GlassCluster(spacing: 10) {
                    Button("取消") {
                        dismiss()
                    }
                    .secondaryGlassButton()
                    .keyboardShortcut(.cancelAction)
                    .disabled(saving)

                    Button("保存") {
                        Task { await save() }
                    }
                    .primaryGlassButton()
                    .keyboardShortcut(.defaultAction)
                    .disabled(saving || !valid)
                }
            }
            .padding(.top, 4)
        }
        .controlSize(.large)
        .padding(24)
        .frame(width: 540)
        .background {
            let forceAmbient = reduceTransparency || forceSolidFallback || isOffscreenPreview
            if #available(macOS 26.0, *), !forceAmbient {
                Color.clear
            } else {
                AmbientCanvasBackground()
            }
        }
        .interactiveDismissDisabled(saving)
        .onAppear { focus = .name }
    }

    private var trimmedName: String { name.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var trimmedURL: String { url.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var trimmedYAML: String { yamlText.trimmingCharacters(in: .whitespacesAndNewlines) }

    private var valid: Bool {
        guard !trimmedName.isEmpty else { return false }
        let changed = trimmedName != profile.name
            || !trimmedURL.isEmpty
            || !trimmedYAML.isEmpty
            || tailscaleUpstream != profile.tailscaleUpstream
        guard changed else { return false }
        if !profile.isLocalYAML && !trimmedURL.isEmpty {
            let value = URLComponents(string: trimmedURL)
            return ["http", "https"].contains(value?.scheme?.lowercased() ?? "") && value?.host?.isEmpty == false
        }
        return true
    }

    private func field<Content: View>(_ label: String, @ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(label)
                .font(.subheadline.weight(.medium))
                .foregroundStyle(EgressTheme.primaryText)
            content().labelsHidden().accessibilityLabel(label)
        }
    }

    private func pickYAMLFile() {
        NSApp.activate(ignoringOtherApps: true)
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [.yaml, .plainText]
        panel.allowsMultipleSelection = false
        panel.canChooseDirectories = false
        panel.message = "选择 Clash / Mihomo YAML 配置文件"
        if panel.runModal() == .OK, let fileURL = panel.url {
            loadYAMLFile(from: fileURL)
        }
    }

    private func handleFileDrop(_ providers: [NSItemProvider]) -> Bool {
        guard let provider = providers.first(where: { $0.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) }) else {
            return false
        }
        provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, _ in
            guard let data = item as? Data,
                  let fileURL = URL(dataRepresentation: data, relativeTo: nil) else { return }
            Task { @MainActor in
                loadYAMLFile(from: fileURL)
            }
        }
        return true
    }

    private func loadYAMLFile(from fileURL: URL) {
        do {
            yamlText = try String(contentsOf: fileURL, encoding: .utf8)
            selectedFileName = fileURL.lastPathComponent
            error = nil
        } catch {
            self.error = "无法读取 YAML 文件：\(error.localizedDescription)"
        }
    }

    private func save() async {
        guard !saving, valid else { return }
        saving = true
        error = nil
        defer { saving = false }
        do {
            try await appState.editProfile(
                profile,
                name: trimmedName,
                url: (!profile.isLocalYAML && !trimmedURL.isEmpty) ? trimmedURL : nil,
                yaml: (profile.isLocalYAML && !trimmedYAML.isEmpty) ? trimmedYAML : nil,
                tailscaleUpstream: tailscaleUpstream != profile.tailscaleUpstream ? tailscaleUpstream : nil
            )
            dismiss()
        } catch {
            self.error = error.localizedDescription
        }
    }
}
