import AppKit
import SwiftUI

final class AppDelegate: NSObject, NSApplicationDelegate {
    var onLaunch: (() -> Void)?

    func applicationDidFinishLaunching(_ notification: Notification) {
        if let dir = PreviewSnapshotter.outputDirectoryFromArgs() {
            Task { @MainActor in
                PreviewSnapshotter.renderAll(to: dir)
                NSApplication.shared.terminate(nil)
            }
            return
        }
        onLaunch?()
    }
}

@main
struct EgresscopeApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    @StateObject private var appState: AppState

    init() {
        let state = AppState()
        _appState = StateObject(wrappedValue: state)
        if PreviewSnapshotter.outputDirectoryFromArgs() == nil {
            state.start()
        }
    }

    var body: some Scene {
        Window("Egresscope", id: "main") {
            mainWindowContent
                .environmentObject(appState)
                .environmentObject(appState.telemetry)
                .tint(EgressTheme.accent)
                .frame(minWidth: 880, minHeight: 600)
        }
        .defaultSize(width: 1000, height: 670)
        .windowStyle(.hiddenTitleBar)

        MenuBarExtra {
            MenuBarView()
                .environmentObject(appState)
                .environmentObject(appState.telemetry)
                .tint(EgressTheme.accent)
        } label: {
            Label {
                Text("Egresscope")
            } icon: {
                Image(systemName: appState.status.running ? (appState.status.tunInterfaceActive ? "shield.lefthalf.filled" : "network") : "network.slash")
            }
        }
        .menuBarExtraStyle(.window)
    }

    @ViewBuilder
    private var mainWindowContent: some View {
        MainWindowView()
    }
}
