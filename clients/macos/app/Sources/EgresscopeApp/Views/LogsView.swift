import AppKit
import SwiftUI
import UniformTypeIdentifiers

struct LogsView: View {
    @EnvironmentObject private var appState: AppState
    @State private var selectedLevel: String = "all"
    @State private var searchText: String = ""
    @State private var autoScroll: Bool = true
    @State private var copiedHint: Bool = false
    @State private var refreshing: Bool = false

    var body: some View {
        let rows = filteredLogs
        VStack(spacing: 12) {
            toolbar(hasRows: !rows.isEmpty, rows: rows)
                .padding(.top, 4)
                .frame(maxWidth: EgressTheme.contentWidth)
                .padding(.horizontal, EgressTheme.inset)
                .frame(maxWidth: .infinity)

            if rows.isEmpty {
                WorkspaceEmptyState(
                    title: appState.logs.isEmpty ? "暂无日志" : "无匹配日志",
                    symbol: "doc.text"
                ) {
                    if selectedLevel != "all" || !searchText.isEmpty {
                        Button("重置筛选") {
                            selectedLevel = "all"
                            searchText = ""
                        }
                        .secondaryGlassButton()
                    }
                }
            } else {
                WorkspaceCard(inset: 0) {
                    ScrollViewReader { proxy in
                        ScrollView {
                            LazyVStack(alignment: .leading, spacing: 0) {
                                let lastId = rows.last?.id
                                ForEach(rows) { entry in
                                    LogRowView(entry: entry)
                                        .equatable()
                                        .id(entry.id)
                                    if entry.id != lastId {
                                        Rectangle()
                                            .fill(EgressTheme.divider)
                                            .opacity(0.6)
                                            .frame(height: 1)
                                            .padding(.leading, 14)
                                    }
                                }
                            }
                            .padding(.vertical, 6)
                        }
                        .egressScrollEdgeEffect()
                        .onChange(of: rows.last?.id) { _, lastId in
                            if autoScroll, let lastId {
                                withAnimation(.easeOut(duration: 0.15)) {
                                    proxy.scrollTo(lastId, anchor: .bottom)
                                }
                            }
                        }
                    }
                }
                .frame(maxWidth: EgressTheme.contentWidth)
                .padding(.horizontal, EgressTheme.inset)
                .padding(.bottom, EgressTheme.inset)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
    }

    private var isFiltered: Bool {
        selectedLevel != "all" || !searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var currentFilterSummary: String? {
        var parts: [String] = []
        if selectedLevel != "all" {
            parts.append("level=\(selectedLevel)")
        }
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        if !q.isEmpty {
            parts.append("query=\"\(q)\"")
        }
        return parts.isEmpty ? nil : parts.joined(separator: ", ")
    }

    private func toolbar(hasRows: Bool, rows: [LogEntry]) -> some View {
        HStack(spacing: 10) {
            EgressSegmentedControl(
                title: "日志级别",
                selection: $selectedLevel,
                options: [
                    EgressPickerOption("全部", value: "all"),
                    EgressPickerOption("Info", value: "info"),
                    EgressPickerOption("Warn", value: "warning"),
                    EgressPickerOption("Error", value: "error"),
                    EgressPickerOption("Debug", value: "debug"),
                ]
            )
            .frame(maxWidth: 300)

            Spacer(minLength: 8)

            SearchFieldPill(placeholder: "筛选日志关键词", text: $searchText)
                .frame(minWidth: 140, idealWidth: 190, maxWidth: 230)

            GlassCluster(spacing: 8) {
                Button {
                    autoScroll.toggle()
                    appState.showToast(autoScroll ? "已开启自动跟随最新日志" : "已暂停自动滚动")
                } label: {
                    Label(autoScroll ? "跟随" : "已暂停", systemImage: autoScroll ? "pin.fill" : "pin.slash")
                        .foregroundStyle(autoScroll ? EgressTheme.accentText : EgressTheme.secondaryText)
                }
                .secondaryGlassButton()
                .help(autoScroll ? "新日志到达时自动滚动到底部（点击暂停）" : "已暂停自动滚动（点击恢复）")

                exportControl(rows: rows)

                Button {
                    copyVisibleLogs(rows)
                } label: {
                    Label(copiedHint ? "已复制" : "复制", systemImage: copiedHint ? "checkmark" : "doc.on.doc")
                }
                .secondaryGlassButton()
                .disabled(!hasRows)

                Button {
                    Task {
                        refreshing = true
                        defer { refreshing = false }
                        await appState.refreshLogs(userInitiated: true)
                    }
                } label: {
                    Label(refreshing ? "刷新中" : "刷新", systemImage: "arrow.clockwise")
                }
                .secondaryGlassButton()
                .disabled(refreshing)
            }
        }
    }

    @ViewBuilder
    private func exportControl(rows: [LogEntry]) -> some View {
        let hasAnyLogs = !appState.logs.isEmpty
        if isFiltered && !rows.isEmpty && rows.count != appState.logs.count {
            Menu {
                Button("导出全部日志（\(appState.logs.count) 条）") {
                    presentExportSavePanel(entries: appState.logs, filterSummary: nil)
                }
                Button("导出当前筛选（\(rows.count) 条）") {
                    presentExportSavePanel(entries: rows, filterSummary: currentFilterSummary)
                }
            } label: {
                Label("导出", systemImage: "square.and.arrow.up")
            }
            .menuStyle(.borderlessButton)
            .secondaryGlassButton()
            .help("导出诊断日志到本地文件…")
            .disabled(!hasAnyLogs)
        } else {
            Button {
                presentExportSavePanel(entries: rows.isEmpty ? appState.logs : rows, filterSummary: currentFilterSummary)
            } label: {
                Label("导出", systemImage: "square.and.arrow.up")
            }
            .secondaryGlassButton()
            .help("导出诊断日志到本地文件…")
            .disabled(!hasAnyLogs)
        }
    }

    private var filteredLogs: [LogEntry] {
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        return appState.logs.filter { entry in
            let levelOK = selectedLevel == "all" || entry.level.lowercased() == selectedLevel
            let queryOK = q.isEmpty
                || entry.message.localizedCaseInsensitiveContains(q)
                || entry.source.localizedCaseInsensitiveContains(q)
            return levelOK && queryOK
        }
    }

    private func copyVisibleLogs(_ rows: [LogEntry]) {
        let text = rows
            .map { "\(LogRowView.formatTime($0.timestamp)) [\($0.level.uppercased())] [\($0.source)] \($0.message)" }
            .joined(separator: "\n")
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
        copiedHint = true
        appState.showToast("已复制 \(rows.count) 条日志到剪贴板")
        Task {
            try? await Task.sleep(for: .seconds(1.5))
            copiedHint = false
        }
    }

    private func presentExportSavePanel(entries: [LogEntry], filterSummary: String?) {
        guard !entries.isEmpty else {
            appState.errorBanner = "当前没有可导出的日志。"
            return
        }
        let context = DiagnosticContext.from(appState: appState)
        let content = LogExporter.format(entries: entries, context: context, filterSummary: filterSummary)

        NSApp.activate(ignoringOtherApps: true)
        let panel = NSSavePanel()
        panel.title = "导出 Egresscope 日志"
        panel.message = "将包含运行环境诊断信息（已脱敏）与 \(entries.count) 条日志记录"
        panel.prompt = "保存日志"
        panel.directoryURL = LogExporter.defaultExportDirectory()
        panel.nameFieldStringValue = LogExporter.defaultFilename()
        panel.allowedContentTypes = [.log, .plainText]
        panel.canCreateDirectories = true
        panel.isExtensionHidden = false

        let finishSave: (NSApplication.ModalResponse) -> Void = { response in
            guard response == .OK, let url = panel.url else { return }
            do {
                try LogExporter.write(content: content, to: url)
                appState.errorBanner = nil
                appState.showToast(
                    "已导出 \(entries.count) 条日志：\(url.lastPathComponent)",
                    actionLabel: "在 Finder 中显示"
                ) {
                    NSWorkspace.shared.activateFileViewerSelecting([url])
                }
            } catch {
                appState.errorBanner = "导出日志失败：\(error.localizedDescription)"
            }
        }

        if let window = NSApp.keyWindow ?? NSApp.mainWindow {
            panel.beginSheetModal(for: window, completionHandler: finishSave)
        } else {
            finishSave(panel.runModal())
        }
    }
}

private struct LogRowView: View, Equatable {
    let entry: LogEntry

    private static let timeLock = NSLock()
    private static let timeFormatter: DateFormatter = {
        let df = DateFormatter()
        df.dateFormat = "HH:mm:ss"
        return df
    }()

    static func formatTime(_ date: Date) -> String {
        timeLock.lock()
        defer { timeLock.unlock() }
        return timeFormatter.string(from: date)
    }

    static func == (lhs: LogRowView, rhs: LogRowView) -> Bool {
        lhs.entry == rhs.entry
    }

    var body: some View {
        let tone = colorForLevel(entry.level)
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Text(Self.formatTime(entry.timestamp))
                .font(.system(size: 12, design: .monospaced).monospacedDigit())
                .foregroundStyle(EgressTheme.tertiaryText)
                .frame(width: 66, alignment: .leading)

            Text(entry.level.uppercased())
                .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                .foregroundStyle(tone)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(tone.opacity(0.13), in: Capsule())
                .frame(width: 68, alignment: .leading)

            Text("[\(entry.source)]")
                .font(.system(size: 12, design: .monospaced))
                .foregroundStyle(EgressTheme.secondaryText)
                .frame(width: 68, alignment: .leading)

            Text(entry.message)
                .font(.system(size: 12.5, design: .monospaced))
                .foregroundStyle(EgressTheme.primaryText)
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 6)
    }

    private func colorForLevel(_ level: String) -> Color {
        switch level.lowercased() {
        case "error", "fatal": return EgressTheme.destructive
        case "warning", "warn": return .orange
        case "debug": return .purple
        default: return EgressTheme.accentText
        }
    }
}
