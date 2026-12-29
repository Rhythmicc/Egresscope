import AppKit
import SwiftUI

private enum GatewayDeviceFilter: String, CaseIterable, Identifiable {
    case all = "all"
    case online = "online"
    case custom = "custom"

    var id: String { rawValue }
    var title: String {
        switch self {
        case .all: return "全部"
        case .online: return "在线"
        case .custom: return "自定义"
        }
    }
}

private struct GatewayDeviceEditorContext: Identifiable {
    let id = UUID()
    let device: GatewayDevice?
}

struct GatewayView: View {
    @EnvironmentObject private var appState: AppState
    @State private var searchText: String = ""
    @State private var filter: GatewayDeviceFilter = .all
    @State private var editorContext: GatewayDeviceEditorContext?
    @State private var copiedKey: String?

    private var snap: GatewayDevicesSnapshot { appState.gatewayDevices }
    private var appMode: String { appState.status.settings.mode }
    private var isRuleMode: Bool { appMode == "rule" }
    private var gatewaySwitchOn: Bool {
        appState.status.proxyRunning && appState.status.settings.tunEnabled && appState.status.settings.gatewayMode
    }
    private var effectiveLANIP: String {
        if !appState.status.lanIp.isEmpty { return appState.status.lanIp }
        if !snap.lanIp.isEmpty { return snap.lanIp }
        return ""
    }

    private var filteredDevices: [GatewayDevice] {
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        return snap.devices.filter { dev in
            switch filter {
            case .all: break
            case .online: if !dev.online { return false }
            case .custom: if dev.policy.isEmpty { return false }
            }
            guard !q.isEmpty else { return true }
            return dev.name.localizedCaseInsensitiveContains(q)
                || dev.hostname.localizedCaseInsensitiveContains(q)
                || dev.ip.localizedCaseInsensitiveContains(q)
                || dev.mac.localizedCaseInsensitiveContains(q)
                || dev.vendor.localizedCaseInsensitiveContains(q)
                || dev.note.localizedCaseInsensitiveContains(q)
                || dev.policy.localizedCaseInsensitiveContains(q)
        }
    }

    var body: some View {
        ScrollView(.vertical, showsIndicators: true) {
            VStack(spacing: 14) {
                gatewayHeroCard
                workModeSyncBanner
                devicesWorkspaceCard
            }
            .frame(maxWidth: EgressTheme.contentWidth)
            .frame(maxWidth: .infinity)
            .padding(.horizontal, EgressTheme.inset)
            .padding(.top, 4)
            .padding(.bottom, 26)
        }
        .egressScrollEdgeEffect()
        .onAppear {
            if appState.connected {
                Task { await appState.refreshGatewayDevices() }
            }
        }
        .sheet(item: $editorContext) { ctx in
            GatewayDeviceEditorSheet(
                existing: ctx.device,
                availablePolicies: policyOptions
            )
            .environmentObject(appState)
        }
    }

    // MARK: - Card 1: Gateway Mode Control & Addresses

    private var gatewayHeroCard: some View {
        let statusTone: Color = {
            if appState.status.gatewayActive { return .green }
            if appState.status.proxyRunning && appState.status.settings.allowLan { return EgressTheme.teal }
            return .secondary
        }()
        let statusLabel: String = {
            if appState.status.gatewayActive { return "运行中" }
            if gatewaySwitchOn { return "启动中" }
            if appState.status.proxyRunning && appState.status.settings.allowLan { return "仅代理" }
            return "未开启"
        }()

        return WorkspaceCard(inset: 18, radius: 20) {
            VStack(alignment: .leading, spacing: 14) {
                HStack(alignment: .center, spacing: 12) {
                    FeatureIcon(
                        symbol: "wifi.router",
                        tone: appState.status.gatewayActive ? .green : EgressTheme.secondaryText,
                        size: 38
                    )

                    Text("透明网关")
                        .font(.system(size: 17, weight: .bold, design: .rounded))
                        .foregroundStyle(EgressTheme.primaryText)

                    StatusPill(
                        label: statusLabel,
                        symbol: appState.status.gatewayActive ? "checkmark.circle.fill" : "network",
                        tone: statusTone
                    )

                    Spacer(minLength: 10)

                    HStack(spacing: 8) {
                        if !appState.status.privileged {
                            Image(systemName: "lock.fill")
                                .font(.caption)
                                .foregroundStyle(.orange)
                        }
                        Toggle("开启透明网关", isOn: Binding(
                            get: { gatewaySwitchOn },
                            set: { enabled in Task { await appState.setGatewayMode(enabled) } }
                        ))
                        .toggleStyle(.egressSwitch(showsLabel: false))
                        .disabled(!appState.connected)
                    }
                }

                HStack(spacing: 12) {
                    addressTile(
                        id: "gateway-ip",
                        title: "网关 / DNS",
                        value: effectiveLANIP.isEmpty ? "—" : effectiveLANIP,
                        copyValue: effectiveLANIP,
                        accent: appState.status.gatewayActive
                    )

                    addressTile(
                        id: "mixed-port",
                        title: "HTTP / SOCKS5",
                        value: effectiveLANIP.isEmpty ? ":\(appState.status.settings.mixedPort)" : "\(effectiveLANIP):\(appState.status.settings.mixedPort)",
                        copyValue: effectiveLANIP.isEmpty ? "" : "\(effectiveLANIP):\(appState.status.settings.mixedPort)",
                        accent: false,
                        trailingToggle: gatewaySwitchOn ? nil : Binding(
                            get: { appState.status.settings.allowLan },
                            set: { enabled in Task { await appState.setAllowLan(enabled) } }
                        )
                    )
                }

                if !appState.status.privileged {
                    HStack(spacing: 10) {
                        Image(systemName: "lock.shield")
                            .foregroundStyle(.orange)
                        Text("需要系统服务权限")
                            .font(.system(size: 13))
                            .foregroundStyle(EgressTheme.secondaryText)
                        Spacer(minLength: 8)
                        Button("授权开启") {
                            Task { await appState.installServiceMode(enableTUNAfterward: true) }
                        }
                        .primaryGlassButton()
                        .controlSize(.small)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .background(Color.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .strokeBorder(Color.orange.opacity(0.24), lineWidth: 1)
                    }
                }
            }
        }
    }

    private func addressTile(
        id: String,
        title: String,
        value: String,
        copyValue: String,
        accent: Bool,
        trailingToggle: Binding<Bool>? = nil
    ) -> some View {
        HStack(alignment: .center, spacing: 10) {
            VStack(alignment: .leading, spacing: 4) {
                Text(title)
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(EgressTheme.secondaryText)
                Text(value)
                    .font(.system(size: 15.5, weight: .bold, design: .monospaced).monospacedDigit())
                    .foregroundStyle(EgressTheme.primaryText)
                    .lineLimit(1)
                    .textSelection(.enabled)
            }

            Spacer(minLength: 6)

            if let trailingToggle {
                Toggle("局域网共享", isOn: trailingToggle)
                    .toggleStyle(.egressSwitch(showsLabel: false))
                    .scaleEffect(0.84)
                    .disabled(!appState.connected)
            } else if !copyValue.isEmpty {
                Button {
                    copyText(copyValue, key: id)
                } label: {
                    Image(systemName: copiedKey == id ? "checkmark" : "doc.on.doc")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(copiedKey == id ? .green : EgressTheme.secondaryText)
                        .frame(width: 28, height: 28)
                        .contentShape(RoundedRectangle(cornerRadius: 7, style: .continuous))
                }
                .buttonStyle(.plain)
                .egressHover(cornerRadius: 7)
                .help("复制 \(copyValue)")
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(accent ? Color.green.opacity(0.26) : EgressTheme.border.opacity(0.55), lineWidth: 1)
        }
    }

    @ViewBuilder
    private var workModeSyncBanner: some View {
        if !isRuleMode {
            let modeText = appMode == "global"
                ? "当前为全局模式\(snap.globalTarget.isEmpty ? "" : "（\(snap.globalTarget)）")，设备已同步走全局出口"
                : "当前为直连模式，设备已同步直连"
            HStack(spacing: 10) {
                Image(systemName: "arrow.triangle.2.circlepath")
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(.orange)
                Text(modeText)
                    .font(.system(size: 13))
                    .foregroundStyle(EgressTheme.primaryText)
                    .lineLimit(1)
                Spacer(minLength: 8)
                Button("切回规则") {
                    Task { await appState.setMode("rule") }
                }
                .secondaryGlassButton()
                .controlSize(.small)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9)
            .background(Color.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(Color.orange.opacity(0.22), lineWidth: 1)
            }
        }
    }

    // MARK: - Card 2: Connected LAN Devices

    private var devicesWorkspaceCard: some View {
        let rows = filteredDevices
        return WorkspaceCard(inset: 0, radius: 20) {
            VStack(spacing: 0) {
                HStack(alignment: .center, spacing: 10) {
                    HStack(spacing: 7) {
                        Text("局域网设备")
                            .font(.system(size: 16, weight: .semibold, design: .rounded))
                            .foregroundStyle(EgressTheme.primaryText)
                        if snap.totalCount > 0 {
                            Text("\(snap.onlineCount)")
                                .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                                .foregroundStyle(EgressTheme.secondaryText)
                                .padding(.horizontal, 7)
                                .padding(.vertical, 2)
                                .background(EgressTheme.bentoInsetSurface, in: Capsule())
                        }
                    }
                    .fixedSize()

                    Spacer(minLength: 6)

                    SearchFieldPill(placeholder: "搜索设备或 IP", text: $searchText)
                        .frame(minWidth: 140, idealWidth: 196, maxWidth: 230)

                    EgressSegmentedControl(
                        title: "设备筛选",
                        selection: $filter,
                        options: GatewayDeviceFilter.allCases.map { .init($0.title, value: $0) }
                    )
                    .controlSize(.small)
                    .frame(width: 200)

                    Button {
                        Task { await appState.refreshGatewayDevices(userInitiated: true) }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                            .font(.system(size: 12.5, weight: .medium))
                    }
                    .secondaryGlassButton()
                    .controlSize(.small)
                    .help("重新探测局域网设备")
                    .disabled(!appState.connected)

                    Button {
                        editorContext = GatewayDeviceEditorContext(device: nil)
                    } label: {
                        Label("添加", systemImage: "plus")
                    }
                    .primaryGlassButton()
                    .controlSize(.small)
                    .fixedSize()
                    .disabled(!appState.connected)
                }
                .padding(.horizontal, 18)
                .padding(.vertical, 14)

                Rectangle()
                    .fill(EgressTheme.divider)
                    .frame(height: 1)

                if rows.isEmpty {
                    VStack(spacing: 8) {
                        Image(systemName: searchText.isEmpty ? "wifi.router" : "magnifyingglass")
                            .font(.system(size: 26))
                            .foregroundStyle(EgressTheme.tertiaryText)
                        Text(searchText.isEmpty ? "暂无局域网设备" : "无匹配设备")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(EgressTheme.secondaryText)
                    }
                    .padding(.vertical, 36)
                    .frame(maxWidth: .infinity)
                } else {
                    LazyVStack(spacing: 0) {
                        let lastID = rows.last?.id
                        ForEach(rows) { dev in
                            GatewayDeviceRow(
                                device: dev,
                                isRuleMode: isRuleMode,
                                policyOptions: policyOptions,
                                onSelectPolicy: { nextPolicy in
                                    Task { await appState.setGatewayDevicePolicy(device: dev, policy: nextPolicy) }
                                },
                                onEdit: {
                                    editorContext = GatewayDeviceEditorContext(device: dev)
                                },
                                onInspectConnections: {
                                    appState.inspectConnectionsForDevice(dev)
                                },
                                onCopy: { text in
                                    copyText(text, key: "dev-\(dev.id)")
                                },
                                onDisconnect: {
                                    Task { await appState.disconnectGatewayDevice(dev) }
                                },
                                onDelete: {
                                    Task { await appState.deleteGatewayDevice(dev) }
                                }
                            )
                            if dev.id != lastID {
                                Rectangle()
                                    .fill(EgressTheme.divider)
                                    .frame(height: 1)
                                    .padding(.leading, 66)
                            }
                        }
                    }
                }
            }
        }
    }

    private var policyOptions: [EgressPickerOption<String>] {
        var opts: [EgressPickerOption<String>] = [
            .init("跟随规则", value: "")
        ]
        var seen: Set<String> = [""]
        let source = snap.availablePolicies.isEmpty
            ? ["DIRECT", "🚀 节点选择", "REJECT"]
            : snap.availablePolicies
        for pol in source where seen.insert(pol).inserted {
            let label: String
            switch pol {
            case "DIRECT": label = "全局直连"
            case "REJECT": label = "禁止联网"
            default: label = pol
            }
            opts.append(.init(label, value: pol))
        }
        return opts
    }

    private func copyText(_ text: String, key: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
        copiedKey = key
        appState.showToast("已复制：\(text)")
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.6) {
            if copiedKey == key { copiedKey = nil }
        }
    }
}

private struct GatewayDeviceRow: View {
    let device: GatewayDevice
    let isRuleMode: Bool
    let policyOptions: [EgressPickerOption<String>]
    let onSelectPolicy: (String) -> Void
    let onEdit: () -> Void
    let onInspectConnections: () -> Void
    let onCopy: (String) -> Void
    let onDisconnect: () -> Void
    let onDelete: () -> Void

    @State private var hovered = false

    private var displayTitle: String {
        device.name.isEmpty ? device.ip : device.name
    }

    private var statusColor: Color {
        if device.policy == "REJECT" && isRuleMode { return .red }
        if device.activeConnections > 0 { return .green }
        if device.online { return EgressTheme.teal }
        return EgressTheme.tertiaryText
    }

    private var subtitleText: String? {
        var parts: [String] = []
        if displayTitle != device.ip && !device.ip.isEmpty {
            parts.append(device.ip)
        }
        let vendor = device.vendor.trimmingCharacters(in: .whitespacesAndNewlines)
        if !vendor.isEmpty && vendor != "隐私 MAC" && !displayTitle.localizedCaseInsensitiveContains(vendor) {
            parts.append(vendor)
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    var body: some View {
        HStack(alignment: .center, spacing: 12) {
            ZStack(alignment: .bottomTrailing) {
                Image(systemName: device.sfSymbol)
                    .font(.system(size: 15.5, weight: .semibold))
                    .foregroundStyle(device.online ? EgressTheme.primaryText : EgressTheme.secondaryText)
                    .frame(width: 36, height: 36)
                    .background(EgressTheme.bentoInsetSurface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                Circle()
                    .fill(statusColor)
                    .frame(width: 8.5, height: 8.5)
                    .overlay { Circle().stroke(EgressTheme.bentoSurface, lineWidth: 1.5) }
                    .offset(x: 2, y: 2)
            }

            VStack(alignment: .leading, spacing: 2.5) {
                HStack(spacing: 6) {
                    Text(displayTitle)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(EgressTheme.primaryText)
                        .lineLimit(1)

                    if !device.note.isEmpty {
                        Text(device.note)
                            .font(.system(size: 11))
                            .foregroundStyle(EgressTheme.tertiaryText)
                            .lineLimit(1)
                    }
                }

                if let subtitle = subtitleText {
                    Text(subtitle)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .lineLimit(1)
                }
            }
            .frame(minWidth: 160, alignment: .leading)

            Spacer(minLength: 8)

            // Live throughput when active; clean silence when online & idle.
            if device.uploadRate > 0 || device.downloadRate > 0 {
                Text("↓ \(ByteFormat.rate(device.downloadRate))  ↑ \(ByteFormat.rate(device.uploadRate))")
                    .font(.system(size: 11.5, weight: .medium, design: .monospaced).monospacedDigit())
                    .foregroundStyle(EgressTheme.secondaryText)
                    .lineLimit(1)
            } else if !device.online {
                Text("离线")
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(EgressTheme.tertiaryText)
            }

            if isRuleMode {
                EgressMenuPicker(
                    title: "设备策略",
                    selection: Binding(
                        get: { device.policy },
                        set: { next in
                            if next != device.policy {
                                onSelectPolicy(next)
                            }
                        }
                    ),
                    options: effectiveOptionsWithSavedPolicy
                )
                .frame(width: 152)
            } else {
                StatusPill(
                    label: device.effectivePolicy,
                    symbol: "arrow.triangle.2.circlepath",
                    tone: .orange
                )
            }

            Menu {
                Button {
                    onEdit()
                } label: {
                    Label("编辑设备…", systemImage: "pencil")
                }
                Button {
                    onInspectConnections()
                } label: {
                    Label("查看实时连接", systemImage: "arrow.left.arrow.right.circle")
                }
                Divider()
                if !device.ip.isEmpty {
                    Button {
                        onCopy(device.ip)
                    } label: {
                        Label("复制 IP (\(device.ip))", systemImage: "doc.on.doc")
                    }
                }
                if !device.mac.isEmpty {
                    Button {
                        onCopy(device.mac)
                    } label: {
                        Label("复制 MAC (\(device.mac))", systemImage: "cpu")
                    }
                }
                if device.online || device.activeConnections > 0 {
                    Divider()
                    Button {
                        onDisconnect()
                    } label: {
                        Label("断开活跃连接", systemImage: "bolt.slash")
                    }
                }
                if device.saved {
                    Divider()
                    Button(role: .destructive) {
                        onDelete()
                    } label: {
                        Label("恢复默认并移除记录", systemImage: "trash")
                    }
                }
            } label: {
                Image(systemName: "ellipsis")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(hovered ? EgressTheme.primaryText : EgressTheme.secondaryText)
                    .frame(width: 28, height: 28)
                    .contentShape(RoundedRectangle(cornerRadius: 7, style: .continuous))
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .frame(width: 28, height: 28)
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 11)
        .background(hovered ? EgressTheme.hoverSurface : Color.clear)
        .contentShape(Rectangle())
        .onTapGesture(count: 2) { onEdit() }
        .onHover { hovered = $0 }
        .animation(.easeOut(duration: 0.12), value: hovered)
    }

    private var effectiveOptionsWithSavedPolicy: [EgressPickerOption<String>] {
        if device.policy.isEmpty || policyOptions.contains(where: { $0.value == device.policy }) {
            return policyOptions
        }
        return policyOptions + [.init(device.policy, value: device.policy)]
    }
}

private struct GatewayDeviceEditorSheet: View {
    @EnvironmentObject private var appState: AppState
    @Environment(\.dismiss) private var dismiss

    let existing: GatewayDevice?
    let availablePolicies: [EgressPickerOption<String>]

    @State private var ip: String = ""
    @State private var mac: String = ""
    @State private var name: String = ""
    @State private var icon: String = "generic"
    @State private var policy: String = ""
    @State private var note: String = ""
    @State private var saving: Bool = false
    @State private var localError: String?

    private static let iconOptions: [EgressPickerOption<String>] = [
        .init("通用设备", value: "generic"),
        .init("台式机 / Mac", value: "desktop"),
        .init("笔记本", value: "laptop"),
        .init("手机", value: "phone"),
        .init("平板", value: "tablet"),
        .init("智能音箱", value: "speaker"),
        .init("Apple TV / 电视", value: "tv"),
        .init("游戏主机", value: "game"),
        .init("NAS / 服务器", value: "server"),
        .init("智能家居", value: "iot"),
        .init("路由器", value: "router"),
    ]

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                Text(existing == nil ? "添加局域网设备" : "编辑设备")
                    .font(.system(size: 17, weight: .bold))
                    .foregroundStyle(EgressTheme.primaryText)
                Spacer()
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 17))
                        .foregroundStyle(EgressTheme.tertiaryText)
                }
                .buttonStyle(.plain)
            }

            if let localError {
                Text(localError)
                    .font(.system(size: 12.5))
                    .foregroundStyle(.red)
            }

            VStack(alignment: .leading, spacing: 12) {
                formField("设备名称") {
                    TextField("例如：客厅 Apple TV / 卧室 PS5", text: $name)
                        .textFieldStyle(.roundedBorder)
                }

                formField("局域网 IP") {
                    TextField("192.168.31.120", text: $ip)
                        .textFieldStyle(.roundedBorder)
                        .font(.system(size: 13, design: .monospaced))
                }

                formField("MAC 地址") {
                    TextField("可选（用于 DHCP 自动跟随）", text: $mac)
                        .textFieldStyle(.roundedBorder)
                        .font(.system(size: 13, design: .monospaced))
                }

                HStack(spacing: 12) {
                    formField("设备类型") {
                        EgressMenuPicker(
                            title: "设备类型",
                            selection: $icon,
                            options: Self.iconOptions
                        )
                    }

                    formField("节点策略") {
                        EgressMenuPicker(
                            title: "节点策略",
                            selection: $policy,
                            options: availablePolicies
                        )
                    }
                }

                formField("备注") {
                    TextField("可选", text: $note)
                        .textFieldStyle(.roundedBorder)
                }
            }

            HStack {
                Spacer()
                Button("取消") { dismiss() }
                    .secondaryGlassButton()
                Button(saving ? "保存中..." : "保存") {
                    Task { await save() }
                }
                .primaryGlassButton()
                .disabled(saving || ip.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(22)
        .frame(width: 440)
        .onAppear {
            if let d = existing {
                ip = d.ip
                mac = d.mac
                name = d.alias.isEmpty ? (d.saved ? d.name : "") : d.alias
                icon = d.icon.isEmpty ? "generic" : d.icon
                policy = d.policy
                note = d.note
            }
        }
    }

    private func formField<Content: View>(_ label: String, @ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(label)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(EgressTheme.secondaryText)
            content()
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func save() async {
        saving = true
        localError = nil
        defer { saving = false }
        do {
            try await appState.saveGatewayDevice(
                existingId: existing?.id,
                ip: ip.trimmingCharacters(in: .whitespacesAndNewlines),
                mac: mac.trimmingCharacters(in: .whitespacesAndNewlines),
                name: name.trimmingCharacters(in: .whitespacesAndNewlines),
                icon: icon,
                policy: policy,
                note: note.trimmingCharacters(in: .whitespacesAndNewlines)
            )
            dismiss()
        } catch {
            localError = error.localizedDescription
        }
    }
}
