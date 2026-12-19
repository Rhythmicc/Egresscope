import AppKit
import SwiftUI

struct LogsView: View {
    @EnvironmentObject private var appState: AppState
    @State private var selectedLevel: String = "all"
    @State private var searchText: String = ""
    @State private var autoScroll: Bool = true
    @State private var copiedHint: Bool = false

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
            .frame(maxWidth: 320)

            Spacer(minLength: 8)

            SearchFieldPill(placeholder: "筛选日志关键词", text: $searchText)
                .frame(minWidth: 160, idealWidth: 210, maxWidth: 250)

            GlassCluster(spacing: 8) {
                Button {
                    autoScroll.toggle()
                } label: {
                    Image(systemName: autoScroll ? "arrow.down.to.line.circle.fill" : "arrow.down.to.line.circle")
                        .foregroundStyle(autoScroll ? EgressTheme.accentText : EgressTheme.secondaryText)
                        .accessibilityLabel(autoScroll ? "已开启自动滚动" : "已暂停自动滚动")
                }
                .secondaryGlassButton()
                .help(autoScroll ? "自动滚动：开" : "自动滚动：关")

                Button {
                    copyVisibleLogs(rows)
                } label: {
                    Label(copiedHint ? "已复制" : "复制", systemImage: copiedHint ? "checkmark" : "doc.on.doc")
                }
                .secondaryGlassButton()
                .disabled(!hasRows)

                Button {
                    Task { await appState.refreshLogs() }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .secondaryGlassButton()
            }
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
        Task {
            try? await Task.sleep(for: .seconds(1.5))
            copiedHint = false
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
