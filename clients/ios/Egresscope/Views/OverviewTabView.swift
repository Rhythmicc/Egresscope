import SwiftUI

struct OverviewTabView: View {
    @EnvironmentObject private var appState: IOSAppState
    @State private var showLogsSheet = false
    @State private var showUpdateSheet = false
    @State private var showDiagnosticsSheet = false

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 12) {
                    if let err = appState.bannerError {
                        bannerCard(text: err, tint: IOSTheme.red) { appState.bannerError = nil }
                    }
                    if let notice = appState.bannerNotice {
                        bannerCard(text: notice, tint: IOSTheme.green) { appState.bannerNotice = nil }
                    }
                    if !AppGroupConfig.hasSharedContainer {
                        bannerCard(
                            text: "未检测到共享 App Group（\(AppGroupConfig.appGroupID)），请确认签名证书与描述文件同时启用了 App Groups 与 Network Extension。",
                            tint: IOSTheme.orange,
                            onDismiss: nil
                        )
                    }

                    heroConnectCard
                    trafficMetricsGrid
                    routingModeCard
                    quickSummaryCard
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
            }
            .background(IOSTheme.pageBackground)
            .navigationTitle("Egresscope")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItemGroup(placement: .topBarTrailing) {
                    if appState.availableUpdate != nil {
                        Button {
                            showUpdateSheet = true
                        } label: {
                            Image(systemName: "arrow.down.circle.fill")
                                .foregroundStyle(IOSTheme.accent)
                        }
                    }
                    Button {
                        showLogsSheet = true
                    } label: {
                        Image(systemName: "doc.text")
                    }
                    Button {
                        showDiagnosticsSheet = true
                    } label: {
                        Image(systemName: "info.circle")
                    }
                }
            }
            .sheet(isPresented: $showLogsSheet) {
                LogsSheetView().environmentObject(appState)
            }
            .sheet(isPresented: $showUpdateSheet) {
                UpdateSheetView().environmentObject(appState)
            }
            .sheet(isPresented: $showDiagnosticsSheet) {
                DiagnosticsSheetView(showUpdateSheet: $showUpdateSheet)
                    .environmentObject(appState)
            }
        }
    }

    private func bannerCard(text: String, tint: Color, onDismiss: (() -> Void)?) -> some View {
        HStack(alignment: .top, spacing: 8) {
            Image(systemName: tint == IOSTheme.green ? "checkmark.circle.fill" : "exclamationmark.triangle.fill")
                .foregroundStyle(tint)
                .font(.subheadline)
            Text(text)
                .font(.caption)
                .foregroundStyle(.primary)
                .frame(maxWidth: .infinity, alignment: .leading)
            if let onDismiss {
                Button(action: onDismiss) {
                    Image(systemName: "xmark")
                        .font(.caption2.weight(.bold))
                        .foregroundStyle(.secondary)
                }
            }
        }
        .padding(11)
        .background(tint.opacity(0.12), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private var heroConnectCard: some View {
        IOSCard(padding: 16) {
            VStack(alignment: .leading, spacing: 14) {
                HStack(alignment: .center) {
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 8) {
                            Circle()
                                .fill(appState.isConnected ? IOSTheme.green : (appState.isTransitioningVPN ? IOSTheme.orange : Color.secondary.opacity(0.45)))
                                .frame(width: 9, height: 9)
                            Text(appState.vpnManager.statusLabel)
                                .font(.headline)
                        }
                        Text(appState.activeProfileSummaryTitle)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                    }
                    Spacer()
                    Button {
                        Task { await appState.toggleVPN() }
                    } label: {
                        HStack(spacing: 6) {
                            if appState.isTransitioningVPN {
                                ProgressView()
                                    .tint(.white)
                                    .scaleEffect(0.8)
                            } else {
                                Image(systemName: appState.isConnected ? "stop.fill" : "play.fill")
                                    .font(.subheadline)
                            }
                            Text(appState.isConnected ? "断开" : "连接")
                                .font(.subheadline.weight(.semibold))
                        }
                        .foregroundStyle(.white)
                        .padding(.horizontal, 18)
                        .padding(.vertical, 10)
                        .background(appState.isConnected ? IOSTheme.red : IOSTheme.accent, in: Capsule())
                    }
                    .disabled(appState.isTransitioningVPN)
                }

                Divider()

                HStack(spacing: 12) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("当前首选出口")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                        Text(appState.primaryEgressName)
                            .font(.footnote.weight(.semibold))
                            .lineLimit(1)
                    }
                    Spacer()
                    if !appState.primaryAnchorCity.isEmpty {
                        StatusPill(text: "锚定 \(appState.primaryAnchorCity)", tint: IOSTheme.accent)
                    }
                    if appState.status.tailscale.enabled {
                        StatusPill(
                            text: appState.status.tailscale.tailscaleIp.isEmpty ? "Tailscale" : appState.status.tailscale.tailscaleIp,
                            tint: appState.status.tailscale.state == "connected" ? IOSTheme.green : IOSTheme.orange
                        )
                    }
                }
            }
        }
    }

    private var trafficMetricsGrid: some View {
        let cols = [GridItem(.flexible(), spacing: 10), GridItem(.flexible(), spacing: 10)]
        return LazyVGrid(columns: cols, spacing: 10) {
            metricTile(
                title: "实时下载",
                value: ByteFormat.rate(appState.status.traffic.down),
                sub: "累计 \(ByteFormat.bytes(appState.status.downloadTotal))",
                tint: IOSTheme.accent
            )
            metricTile(
                title: "实时上传",
                value: ByteFormat.rate(appState.status.traffic.up),
                sub: "累计 \(ByteFormat.bytes(appState.status.uploadTotal))",
                tint: IOSTheme.green
            )
            metricTile(
                title: "智能选路",
                value: appState.smartStatus.evaluation.samples > 0
                    ? String(format: "%.1f%%", appState.smartStatus.evaluation.smartSuccessRate)
                    : "待采样",
                sub: "决策 \(appState.smartStatus.totalDecisions) 次 · 记忆 \(appState.smartStatus.trackedSites) 站",
                tint: IOSTheme.green
            )
            metricTile(
                title: "平均 TTFB",
                value: appState.smartStatus.evaluation.smartAvgTtfbMs > 0
                    ? String(format: "%.0f ms", appState.smartStatus.evaluation.smartAvgTtfbMs)
                    : "—",
                sub: "活跃连接 \(appState.status.activeConnections)",
                tint: .primary
            )
        }
    }

    private func metricTile(title: String, value: String, sub: String, tint: Color) -> some View {
        IOSCard(padding: 12) {
            VStack(alignment: .leading, spacing: 4) {
                Text(title)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                Text(value)
                    .font(.headline.monospacedDigit())
                    .foregroundStyle(tint)
                    .lineLimit(1)
                    .minimumScaleFactor(0.8)
                Text(sub)
                    .font(.caption2.monospacedDigit())
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
        }
    }

    private var routingModeCard: some View {
        IOSCard(padding: 14) {
            VStack(alignment: .leading, spacing: 10) {
                Text("分流模式")
                    .font(.subheadline.weight(.semibold))
                Picker("模式", selection: Binding(
                    get: { appState.status.settings.mode.lowercased() },
                    set: { newMode in Task { await appState.setRoutingMode(newMode) } }
                )) {
                    Text("规则").tag("rule")
                    Text("全局").tag("global")
                    Text("直连").tag("direct")
                }
                .pickerStyle(.segmented)
                if !appState.profiles.isEmpty && appState.status.settings.tailscale.enabled {
                    Divider()
                    Toggle(isOn: Binding(
                        get: { appState.status.settings.proxyEnabled },
                        set: { enabled in Task { await appState.setProxyEnabled(enabled) } }
                    )) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("网络代理")
                                .font(.subheadline.weight(.medium))
                            Text(appState.status.settings.proxyEnabled ? "同时接管公网代理与 Tailscale 组网" : "仅保持 Tailscale 组网，不接管公网流量")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }
                    }
                }
            }
        }
    }

    private var quickSummaryCard: some View {
        IOSCard(padding: 14) {
            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    Text("内核与扩展")
                        .font(.subheadline.weight(.semibold))
                    Spacer()
                    Text("v\(UpdateChecker.currentVersion) · Mihomo \(CoreBridge.version)")
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(.secondary)
                }
                HStack(spacing: 12) {
                    Label("规则集 \(appState.rulesWorkspace.summary.enabledRuleSetCount)/\(appState.rulesWorkspace.summary.ruleSetCount)", systemImage: "shield.lefthalf.filled")
                    Spacer()
                    Label("自定义 \(appState.rulesWorkspace.summary.enabledCustomCount)", systemImage: "slider.horizontal.3")
                }
                .font(.caption)
                .foregroundStyle(.secondary)
            }
        }
    }
}

private struct LogsSheetView: View {
    @EnvironmentObject private var appState: IOSAppState
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            List {
                ForEach(appState.logs.reversed()) { item in
                    VStack(alignment: .leading, spacing: 3) {
                        HStack {
                            Text(item.source.uppercased())
                                .font(.caption2.weight(.bold))
                                .foregroundStyle(IOSTheme.accent)
                            Text(item.level.uppercased())
                                .font(.caption2.weight(.semibold))
                                .foregroundStyle(item.level == "error" ? IOSTheme.red : .secondary)
                            Spacer()
                            Text(item.timestamp, style: .time)
                                .font(.caption2.monospacedDigit())
                                .foregroundStyle(.secondary)
                        }
                        Text(item.message)
                            .font(.caption.monospaced())
                            .textSelection(.enabled)
                    }
                    .padding(.vertical, 2)
                }
            }
            .navigationTitle("运行日志")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button("关闭") { dismiss() }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        Task { await appState.refreshLogs() }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                    }
                }
            }
            .task { await appState.refreshLogs() }
        }
    }
}

private struct UpdateSheetView: View {
    @EnvironmentObject private var appState: IOSAppState
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if let upd = appState.availableUpdate {
                        IOSCard(padding: 16) {
                            VStack(alignment: .leading, spacing: 8) {
                                Text("发现新版本 v\(upd.version)")
                                    .font(.headline)
                                if let asset = upd.assetName {
                                    Text("\(asset)\(upd.assetSizeBytes.map { " · \(ByteFormat.bytes($0))" } ?? "")")
                                        .font(.caption)
                                        .foregroundStyle(.secondary)
                                }
                                if !upd.notes.isEmpty {
                                    Divider()
                                    Text(upd.notes)
                                        .font(.footnote)
                                        .foregroundStyle(.primary)
                                }
                            }
                        }
                        HStack(spacing: 10) {
                            if let dl = upd.downloadURL {
                                Button {
                                    openURL(dl)
                                } label: {
                                    Text("下载 IPA")
                                        .font(.subheadline.weight(.semibold))
                                        .frame(maxWidth: .infinity)
                                        .padding(.vertical, 12)
                                        .background(IOSTheme.accent, in: RoundedRectangle(cornerRadius: 12))
                                        .foregroundStyle(.white)
                                }
                            }
                            Button {
                                openURL(upd.releasePageURL)
                            } label: {
                                Text("打开发布页")
                                    .font(.subheadline.weight(.semibold))
                                    .frame(maxWidth: .infinity)
                                    .padding(.vertical, 12)
                                    .background(IOSTheme.subtleFill, in: RoundedRectangle(cornerRadius: 12))
                                    .foregroundStyle(.primary)
                            }
                        }
                    } else {
                        Text("当前已是最新版本 v\(UpdateChecker.currentVersion)。")
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .padding()
                    }
                }
                .padding(14)
            }
            .background(IOSTheme.pageBackground)
            .navigationTitle("检查更新")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("关闭") { dismiss() }
                }
            }
        }
    }
}

private struct DiagnosticsSheetView: View {
    @EnvironmentObject private var appState: IOSAppState
    @Binding var showUpdateSheet: Bool
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            List {
                Section("应用与签名信息") {
                    LabeledContent("版本", value: "v\(UpdateChecker.currentVersion)")
                    LabeledContent("内核", value: "Mihomo \(CoreBridge.version)")
                    LabeledContent("Bundle ID", value: AppGroupConfig.mainBundleID)
                    LabeledContent("Tunnel ID", value: AppGroupConfig.extensionBundleID)
                    LabeledContent("App Group", value: AppGroupConfig.appGroupID)
                    LabeledContent("共享容器", value: AppGroupConfig.hasSharedContainer ? "正常" : "不可用")
                    LabeledContent("扩展内存软限", value: "36 MiB (Jetsam 安全上限)")
                }

                Section("更新") {
                    Button {
                        Task {
                            await appState.checkForUpdates(silent: false)
                            if appState.availableUpdate != nil {
                                dismiss()
                                showUpdateSheet = true
                            }
                        }
                    } label: {
                        HStack {
                            Text("检查 GitHub Release 新版本")
                            Spacer()
                            if appState.isCheckingUpdate {
                                ProgressView()
                            }
                        }
                    }
                }
            }
            .navigationTitle("关于与诊断")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }
                }
            }
        }
    }
}
