import SwiftUI

struct RootTabView: View {
    @EnvironmentObject private var appState: IOSAppState
    @State private var selectedTab = 0

    var body: some View {
        TabView(selection: $selectedTab) {
            OverviewTabView()
                .tabItem { Label("概览", systemImage: "square.grid.2x2") }
                .tag(0)

            ProxiesTabView()
                .tabItem { Label("节点", systemImage: "point.3.connected.trianglepath.dotted") }
                .tag(1)

            ProfilesTabView()
                .tabItem { Label("订阅", systemImage: "tray.full") }
                .tag(2)

            RulesTabView()
                .tabItem { Label("规则", systemImage: "list.bullet.rectangle") }
                .tag(3)

            TailscaleTabView()
                .tabItem { Label("组网", systemImage: "network.badge.shield.half.filled") }
                .tag(4)
        }
        .tint(IOSTheme.accent)
    }
}
