import AppKit
import SwiftUI

enum AppDockPolicy {
    static let defaultsKey = "egresscope.showInDock"
    static let openMainWindowNotification = Notification.Name("egresscope.openMainWindow")

    static var showInDock: Bool {
        UserDefaults.standard.bool(forKey: defaultsKey)
    }

    @MainActor
    static func apply(_ show: Bool) {
        let target: NSApplication.ActivationPolicy = show ? .regular : .accessory
        if NSApp.activationPolicy() != target {
            NSApp.setActivationPolicy(target)
        }
    }
}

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
        AppDockPolicy.apply(AppDockPolicy.showInDock)
        onLaunch?()
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !flag {
            NotificationCenter.default.post(name: AppDockPolicy.openMainWindowNotification, object: nil)
        } else {
            sender.activate(ignoringOtherApps: true)
        }
        return true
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
        .commands {
            CommandGroup(after: .appInfo) {
                Button("检查更新…") {
                    appState.selectedTab = .settings
                    if let mainWindow = NSApp.windows.first(where: { $0.title == "Egresscope" }) {
                        mainWindow.makeKeyAndOrderFront(nil)
                    } else {
                        NotificationCenter.default.post(name: AppDockPolicy.openMainWindowNotification, object: nil)
                    }
                    NSApp.activate(ignoringOtherApps: true)
                    Task { await appState.checkForUpdates(silent: false) }
                }
            }
        }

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
