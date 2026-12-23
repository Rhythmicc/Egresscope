import SwiftUI

@main
struct EgresscopeIOSApp: App {
    @StateObject private var appState = IOSAppState()
    @Environment(\.scenePhase) private var scenePhase

    var body: some Scene {
        WindowGroup {
            RootTabView()
                .environmentObject(appState)
                .task {
                    await appState.bootstrap()
                    await appState.checkForUpdates(silent: true)
                }
                .onChange(of: scenePhase) { newPhase in
                    if newPhase == .active {
                        appState.onSceneActive()
                    }
                }
        }
    }
}
