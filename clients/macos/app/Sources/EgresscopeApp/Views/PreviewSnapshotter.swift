import AppKit
import SwiftUI

@MainActor
enum PreviewSnapshotter {
    static func outputDirectoryFromArgs() -> String? {
        let args = CommandLine.arguments
        guard let idx = args.firstIndex(of: "--render-previews"), idx + 1 < args.count else {
            return nil
        }
        return args[idx + 1]
    }

    static func renderAll(to outputDir: String) {
        let fm = FileManager.default
        try? fm.createDirectory(atPath: outputDir, withIntermediateDirectories: true)

        let emptyState = makeEmptyState()
        let activeState = makeActiveDemoState()
        let disconnectedState = makeDisconnectedBannerState()

        // 1. Overview Empty (Light & Dark)
        capture(
            MainWindowView().environmentObject(emptyState).environmentObject(emptyState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/overview-empty-light.png"
        )
        capture(
            MainWindowView().environmentObject(emptyState).environmentObject(emptyState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/overview-empty-dark.png"
        )

        // 2. Overview Active (Light, Dark, Reduce Transparency, Unfocused Light & Dark)
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/overview-active-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/overview-active-dark.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: true,
            to: "\(outputDir)/overview-active-reduce-transparency.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/overview-unfocused-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/overview-unfocused-dark.png"
        )

        // 3. Status/Disconnect Banners (Light & Dark)
        capture(
            MainWindowView().environmentObject(disconnectedState).environmentObject(disconnectedState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/overview-status-banner-light.png"
        )
        capture(
            MainWindowView().environmentObject(disconnectedState).environmentObject(disconnectedState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/overview-status-banner-dark.png"
        )

        // 4. Proxies (Light, Dark, Unfocused Light & Dark)
        activeState.selectedTab = .proxies
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/proxies-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/proxies-dark.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/proxies-unfocused-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/proxies-unfocused-dark.png"
        )

        // 5. Profiles (Light, Dark, Unfocused Light & Dark)
        activeState.selectedTab = .profiles
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/profiles-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/profiles-dark.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/profiles-unfocused-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/profiles-unfocused-dark.png"
        )

        // 5b. Rules (Light & Dark)
        activeState.routeTraceResult = RouteTraceResult(
            target: "chatgpt.com",
            host: "chatgpt.com",
            resolvedIp: nil,
            dnsMode: "fake-ip",
            network: "tcp",
            port: 443,
            sourceIp: nil,
            process: nil,
            tunnelMode: "rule",
            matchedRule: "RULE-SET,egresscope-ai,💬 Ai平台",
            ruleType: "RuleSet",
            rulePayload: "egresscope-ai",
            ruleIndex: 6,
            rulesChecked: 6,
            policy: "💬 Ai平台",
            chains: ["💬 Ai平台", "🇺🇸 美国", "🇺🇸 美国智能", "US-West-03"],
            finalOutbound: "US-West-03",
            outboundType: "AnyTLS",
            supportUdp: true,
            steps: []
        )
        activeState.selectedTab = .rules
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/rules-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/rules-dark.png"
        )

        // 5d. Gateway (Light & Dark)
        let gatewayState = makeActiveDemoState()
        gatewayState.status.proxyRunning = true
        gatewayState.status.mode = "service"
        gatewayState.status.privileged = true
        gatewayState.status.serviceInstalled = true
        gatewayState.status.serviceLoaded = true
        gatewayState.status.settings.proxyEnabled = true
        gatewayState.status.settings.tunEnabled = true
        gatewayState.status.settings.gatewayMode = true
        gatewayState.status.settings.allowLan = true
        gatewayState.status.gatewayActive = true
        gatewayState.status.lanIp = "192.168.31.236"
        gatewayState.gatewayDevices = GatewayDevicesSnapshot(
            gatewayMode: true,
            gatewayActive: true,
            allowLan: true,
            lanIp: "192.168.31.236",
            mixedPort: 7890,
            appMode: "rule",
            globalTarget: "🚀 节点选择",
            availablePolicies: ["DIRECT", "🚀 节点选择", "🇺🇸 美国", "🇯🇵 日本", "🇭🇰 香港", "REJECT"],
            devices: [
                GatewayDevice(id: "d1", mac: "58:d3:49:46:83:aa", ip: "192.168.31.149", name: "客厅", hostname: "HomePod mini", vendor: "Apple", icon: "speaker", policy: "", effectivePolicy: "跟随规则", saved: false, online: true, activeConnections: 3, uploadBytes: 4_200_000, downloadBytes: 38_500_000),
                GatewayDevice(id: "d2", mac: "a8:51:ab:12:4c:10", ip: "192.168.31.151", name: "客厅 Apple TV", hostname: "Apple TV 4K", vendor: "Apple", icon: "tv", policy: "🇺🇸 美国", effectivePolicy: "🇺🇸 美国", saved: true, online: true, activeConnections: 8, uploadBytes: 12_800_000, downloadBytes: 842_000_000),
                GatewayDevice(id: "d3", mac: "68:ab:bc:a6:d1:b6", ip: "192.168.31.108", name: "iPad Pro", hostname: "iPad-Pro.local", vendor: "Apple", icon: "tablet", policy: "", effectivePolicy: "跟随规则", saved: false, online: true, activeConnections: 5, uploadBytes: 9_100_000, downloadBytes: 164_000_000),
                GatewayDevice(id: "d4", mac: "18:ef:3a:ce:57:f7", ip: "192.168.31.148", name: "MacBook Pro", hostname: "macbook-pro.local", vendor: "Apple", icon: "laptop", policy: "🇺🇸 美国", effectivePolicy: "🇺🇸 美国", saved: true, online: true, activeConnections: 14, uploadBytes: 64_000_000, downloadBytes: 512_000_000),
                GatewayDevice(id: "d5", mac: "5c:02:14:2c:a8:ce", ip: "192.168.31.155", name: "Aqara 空调伴侣", hostname: "lumi-acpartner", vendor: "Aqara", icon: "iot", policy: "DIRECT", effectivePolicy: "DIRECT", saved: true, online: true, activeConnections: 1, uploadBytes: 320_000, downloadBytes: 980_000)
            ],
            onlineCount: 5,
            totalCount: 5
        )
        gatewayState.selectedTab = .gateway
        capture(
            MainWindowView().environmentObject(gatewayState).environmentObject(gatewayState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/gateway-light.png"
        )
        capture(
            MainWindowView().environmentObject(gatewayState).environmentObject(gatewayState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/gateway-dark.png"
        )

        // 5c. Mesh: Tailscale (Light, Dark, Auth Banner Light)
        activeState.selectedTab = .mesh
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/tailscale-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/tailscale-dark.png"
        )

        let authState = makeActiveDemoState()
        authState.selectedTab = .mesh
        authState.status.tailscale = TailscaleRuntime(
            enabled: true,
            state: "needs_login",
            loginState: "ready",
            authUrl: "https://login.tailscale.com/a/egresscope-demo-98f21a",
            hostname: "macbook-pro",
            effectiveUpstream: "🇺🇸 美国"
        )
        capture(
            MainWindowView().environmentObject(authState).environmentObject(authState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/tailscale-auth-light.png"
        )

        // 6. Import & Edit Modal Sheets (Light & Dark)
        capture(
            ProfileImportSheet(initialSource: .subscription).environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 540, height: 390),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/sheet-import-light.png"
        )
        capture(
            ProfileImportSheet(initialSource: .subscription).environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 540, height: 390),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/sheet-import-dark.png"
        )
        if let firstProfile = activeState.profiles.first {
            capture(
                ProfileEditSheet(profile: firstProfile).environmentObject(activeState).environmentObject(activeState.telemetry),
                size: CGSize(width: 540, height: 410),
                dark: false,
                reduceTransparency: false,
                to: "\(outputDir)/sheet-edit-light.png"
            )
            capture(
                ProfileEditSheet(profile: firstProfile).environmentObject(activeState).environmentObject(activeState.telemetry),
                size: CGSize(width: 540, height: 410),
                dark: true,
                reduceTransparency: false,
                to: "\(outputDir)/sheet-edit-dark.png"
            )
        }

        // 7. Connections, Logs, Settings, MenuBar
        activeState.selectedTab = .connections
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/connections-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/connections-dark.png"
        )

        activeState.selectedTab = .logs
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/logs-dark.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/logs-unfocused-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/logs-unfocused-dark.png"
        )

        activeState.selectedTab = .settings
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/settings-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/settings-dark.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: false,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/settings-unfocused-light.png"
        )
        capture(
            MainWindowView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 1120, height: 740),
            dark: true,
            reduceTransparency: false,
            inactive: true,
            to: "\(outputDir)/settings-unfocused-dark.png"
        )

        // Settings Mihomo Core Hot-Upgrade card preview (Light & Dark, scrolled tall canvas)
        let coreUpdState = makeActiveDemoState()
        coreUpdState.selectedTab = .settings
        coreUpdState.status.daemonVersion = "0.2.3-179890500"
        coreUpdState.status.coreVersion = "v1.19.36"
        coreUpdState.serviceBinaryMismatch = true
        coreUpdState.coreUpdateState = CoreUpdateState(
            checking: false,
            checkedOnce: true,
            upToDate: false,
            available: CoreUpdateInfo(
                channel: .stable,
                mihomoVersion: "v1.19.36",
                daemonVersion: "0.2.3-179890500",
                buildNumber: 179890500,
                publishedAt: "2027-01-02T16:00:00Z",
                htmlUrl: CoreUpdateChannel.stable.releasePageURL,
                assetName: "Egresscope-Core-v1.19.36-macos-arm64.tar.gz",
                downloadUrl: CoreUpdateChannel.stable.manifestCDNURL,
                assetSizeBytes: 18_450_000,
                expectedArchiveSha256: String(repeating: "a", count: 64),
                expectedBinarySig: nil
            )
        )
        capture(
            SettingsView().environmentObject(coreUpdState).environmentObject(coreUpdState.telemetry)
                .frame(width: 860, height: 1800)
                .background(Color(nsColor: .windowBackgroundColor)),
            size: CGSize(width: 860, height: 1800),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/settings-core-upgrade-light.png"
        )
        capture(
            SettingsView().environmentObject(coreUpdState).environmentObject(coreUpdState.telemetry)
                .frame(width: 860, height: 1800)
                .background(Color(nsColor: .windowBackgroundColor)),
            size: CGSize(width: 860, height: 1800),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/settings-core-upgrade-dark.png"
        )

        capture(
            MenuBarView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 352, height: 610),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/menubar-light.png"
        )
        capture(
            MenuBarView().environmentObject(activeState).environmentObject(activeState.telemetry),
            size: CGSize(width: 352, height: 610),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/menubar-dark.png"
        )
        capture(
            MenuBarStripShowcaseView(dark: false),
            size: CGSize(width: 570, height: 124),
            dark: false,
            reduceTransparency: false,
            to: "\(outputDir)/menubar-strip-light.png"
        )
        capture(
            MenuBarStripShowcaseView(dark: true),
            size: CGSize(width: 570, height: 124),
            dark: true,
            reduceTransparency: false,
            to: "\(outputDir)/menubar-strip-dark.png"
        )
    }

    private static func capture<V: View>(
        _ view: V,
        size: CGSize,
        dark: Bool,
        reduceTransparency: Bool,
        inactive: Bool = false,
        to path: String
    ) {
        let appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        let wrapped = view
            .frame(width: size.width, height: size.height)
            .preferredColorScheme(dark ? .dark : .light)
            .environment(\.controlActiveState, inactive ? .inactive : .key)
            .environment(\.egressForceSolidFallback, reduceTransparency)
            .environment(\.egressIsOffscreenPreview, true)

        let window = NSWindow(
            contentRect: NSRect(origin: CGPoint(x: -10000, y: -10000), size: size),
            styleMask: [.borderless],
            backing: .buffered,
            defer: false
        )
        window.appearance = appearance
        window.isOpaque = true
        window.backgroundColor = dark
            ? NSColor(srgbRed: 0.055, green: 0.067, blue: 0.090, alpha: 1)
            : NSColor(srgbRed: 0.949, green: 0.957, blue: 0.973, alpha: 1)

        let hosting = NSHostingView(rootView: wrapped)
        hosting.appearance = appearance
        hosting.frame = NSRect(origin: .zero, size: size)
        window.contentView = hosting

        let previousAppAppearance = NSApp.appearance
        NSApp.appearance = appearance
        defer { NSApp.appearance = previousAppAppearance }

        let drawBlock = {
            window.layoutIfNeeded()
            hosting.layoutSubtreeIfNeeded()
            RunLoop.main.run(until: Date().addingTimeInterval(0.08))
            hosting.layoutSubtreeIfNeeded()
            window.displayIfNeeded()

            guard let rep = hosting.bitmapImageRepForCachingDisplay(in: hosting.bounds) else {
                return
            }
            hosting.cacheDisplay(in: hosting.bounds, to: rep)
            if let png = rep.representation(using: .png, properties: [:]) {
                try? png.write(to: URL(fileURLWithPath: path))
            }
        }
        if let appearance {
            appearance.performAsCurrentDrawingAppearance(drawBlock)
        } else {
            drawBlock()
        }
        window.close()
    }

    private static func makeEmptyState() -> AppState {
        let st = DaemonStatus(
            running: true,
            mode: "user",
            privileged: false,
            serviceInstalled: false,
            serviceLoaded: false,
            daemonPid: 42101,
            corePid: 42102,
            coreVersion: "v1.19.34",
            lastError: "",
            settings: .default,
            activeProfile: nil,
            traffic: TrafficSample(up: 0, down: 0, timestamp: Date()),
            trafficHistory: [],
            memory: 28 * 1024 * 1024,
            uploadTotal: 0,
            downloadTotal: 0,
            activeConnections: 0,
            sysproxyServices: [],
            tunInterfaceActive: false,
            coreStartedAt: Date().addingTimeInterval(-35),
            lanIp: "192.168.1.46"
        )
        return AppState(previewTab: .overview, status: st, appMemoryBytes: 84 * 1024 * 1024)
    }

    private static func sampleHistory() -> [TrafficSample] {
        let now = Date()
        let downs: [Int64] = [180_000, 420_000, 960_000, 1_450_000, 1_120_000, 2_380_000, 1_940_000, 2_760_000, 1_620_000, 2_180_000, 1_480_000, 1_890_000]
        let ups: [Int64] = [45_000, 90_000, 140_000, 210_000, 180_000, 320_000, 260_000, 410_000, 290_000, 340_000, 220_000, 275_000]
        return downs.indices.map { i in
            TrafficSample(
                up: ups[i],
                down: downs[i],
                timestamp: now.addingTimeInterval(Double(i - downs.count) * 2.0)
            )
        }
    }

    private static func makeActiveDemoState() -> AppState {
        let mainProfile = Profile(
            id: "sub-main-1",
            name: "Egresscope 主订阅",
            url: "https://sub.example.net/sub/secret-token/clash.yaml",
            updatedAt: Date().addingTimeInterval(-600),
            nodeCount: 141,
            upload: 12 * 1024 * 1024 * 1024,
            download: 72 * 1024 * 1024 * 1024,
            total: 500 * 1024 * 1024 * 1024,
            expire: Int64(Date().addingTimeInterval(86400 * 120).timeIntervalSince1970),
            rawFile: "sub-main-1.yaml",
            kind: "subscription",
            sourceHint: "sub.example.net"
        )
        let secondaryProfile = Profile(
            id: "sub-backup-2",
            name: "亚太备用订阅",
            url: "https://backup.example.org/sub/backup-secret/clash.yaml",
            updatedAt: Date().addingTimeInterval(-43200),
            nodeCount: 58,
            upload: 24 * 1024 * 1024 * 1024,
            download: 140 * 1024 * 1024 * 1024,
            total: 200 * 1024 * 1024 * 1024,
            expire: Int64(Date().addingTimeInterval(86400 * 18).timeIntervalSince1970),
            rawFile: "sub-backup-2.yaml",
            kind: "subscription",
            sourceHint: "backup.example.org"
        )
        let localProfile = Profile(
            id: "local-backup-1",
            name: "本地备用配置",
            url: "",
            updatedAt: Date().addingTimeInterval(-3600),
            nodeCount: 12,
            upload: 0,
            download: 0,
            total: 0,
            expire: 0,
            rawFile: "local-backup.yaml",
            kind: "local_yaml",
            sourceHint: "本地 YAML"
        )
        let settings = Settings(
            mode: "rule",
            mixedPort: 7890,
            allowLan: false,
            systemProxy: true,
            tunEnabled: false,
            tunStack: "mixed",
            logLevel: "info",
            controllerAddr: "127.0.0.1:9090",
            geoAutoUpdate: true,
            geoUpdateInterval: 24,
            tailscale: TailscaleConfig(
                enabled: true,
                hostname: "macbook-pro",
                authKeyConfigured: true,
                acceptRoutes: true,
                acceptDns: true,
                defaultUpstream: "🚀 节点选择"
            )
        )
        let geoip = GeoIPStatus(
            available: true,
            fileName: "geoip.metadb",
            path: "/Users/demo/Library/Application Support/Egresscope/core/geoip.metadb",
            size: 8_434_612,
            updatedAt: Date().addingTimeInterval(-7200),
            source: "MetaCubeX/meta-rules-dat",
            geoAutoUpdate: true,
            geoUpdateInterval: 24
        )
        let history = sampleHistory()
        let st = DaemonStatus(
            running: true,
            mode: "user",
            privileged: false,
            serviceInstalled: false,
            serviceLoaded: false,
            daemonPid: 42101,
            corePid: 42102,
            coreVersion: "v1.19.34",
            lastError: "",
            settings: settings,
            activeProfile: mainProfile,
            traffic: history.last!,
            trafficHistory: history,
            memory: 28_800_000,
            uploadTotal: 148 * 1024 * 1024,
            downloadTotal: 1_280 * 1024 * 1024,
            activeConnections: 8,
            sysproxyServices: ["Wi-Fi"],
            tunInterfaceActive: true,
            geoip: geoip,
            coreStartedAt: Date().addingTimeInterval(-2542),
            lanIp: "192.168.1.46",
            tailscale: TailscaleRuntime(
                enabled: true,
                state: "connected",
                tailnetName: "example.github",
                magicDnsSuffix: "tail8f21.ts.net",
                hostname: "macbook-pro",
                effectiveUpstream: "🇺🇸 美国",
                tailscaleIp: "100.88.12.46",
                selfPeer: MeshPeer(
                    id: "self-mbp",
                    name: "macbook-pro",
                    dnsName: "macbook-pro.tail8f21.ts.net",
                    addrs: ["100.88.12.46", "fd7a:115c:a1e0::1246"],
                    os: "macOS",
                    online: true
                ),
                exitNode: "",
                peers: [
                    MeshPeer(
                        id: "n-nas",
                        name: "home-nas",
                        dnsName: "home-nas.tail8f21.ts.net",
                        addrs: ["100.88.12.10", "fd7a:115c:a1e0::1210"],
                        os: "linux",
                        online: true,
                        routes: ["192.168.100.0/24", "10.20.0.0/16"],
                        rxBytes: 428_000_000,
                        txBytes: 94_000_000
                    ),
                    MeshPeer(
                        id: "n-studio",
                        name: "mac-studio",
                        dnsName: "mac-studio.tail8f21.ts.net",
                        addrs: ["100.88.12.22"],
                        os: "macOS",
                        online: true,
                        exitOption: true,
                        rxBytes: 12_500_000,
                        txBytes: 6_200_000
                    ),
                    MeshPeer(
                        id: "n-gpu",
                        name: "gpu-node-01",
                        dnsName: "gpu-node-01.tail8f21.ts.net",
                        addrs: ["100.88.12.31"],
                        os: "linux",
                        online: true,
                        rxBytes: 1_240_000_000,
                        txBytes: 88_000_000
                    ),
                    MeshPeer(
                        id: "n-iphone",
                        name: "iphone-17-pro",
                        dnsName: "iphone-17-pro.tail8f21.ts.net",
                        addrs: ["100.88.12.58"],
                        os: "iOS",
                        online: true
                    ),
                    MeshPeer(
                        id: "n-thinkpad",
                        name: "thinkpad-x1",
                        dnsName: "thinkpad-x1.tail8f21.ts.net",
                        addrs: ["100.88.12.74"],
                        os: "linux",
                        online: false,
                        lastSeen: ISO8601DateFormatter().string(from: Date().addingTimeInterval(-3 * 86400))
                    )
                ],
                onlineCount: 4
            ),
            egress: EgressInfo(
                ip: "104.28.198.42",
                country: "United States",
                countryCode: "US",
                org: "Cluster Logic Inc",
                asn: "AS398324",
                ispType: "机房",
                viaProxy: true,
                checkedAt: Date()
            ),
            services: ServiceProbesSnapshot(
                services: [
                    ServiceProbe(id: "google", name: "Google", delayMs: 142, ok: true),
                    ServiceProbe(id: "github", name: "GitHub", delayMs: 218, ok: true),
                    ServiceProbe(id: "youtube", name: "YouTube", delayMs: 164, ok: true),
                    ServiceProbe(id: "openai", name: "OpenAI", delayMs: 196, ok: true)
                ],
                checkedAt: Date()
            )
        )
        let proxies: [String: ProxyNode] = [
            "🚀 节点选择": ProxyNode(name: "🚀 节点选择", type: "Selector", now: "🇺🇸 美国", all: ["🇺🇸 美国", "🇭🇰 香港", "🇯🇵 日本", "🇸🇬 新加坡", "DIRECT"], udp: true, history: nil),
            "🔧 手动切换": ProxyNode(name: "🔧 手动切换", type: "Selector", now: "US-West-03", all: ["Tokyo-01", "Hong Kong-01", "Singapore-02", "US-West-03"], udp: true, history: nil),
            "🌐 Tailscale": ProxyNode(name: "🌐 Tailscale", type: "Selector", now: "Tailscale", all: ["Tailscale", "DIRECT"], udp: true, history: nil),
            "🇭🇰 香港": ProxyNode(name: "🇭🇰 香港", type: "Selector", now: "Hong Kong-01", all: ["Hong Kong-01"], udp: true, history: nil),
            "🇺🇸 美国": ProxyNode(name: "🇺🇸 美国", type: "Selector", now: "US-West-03", all: ["US-West-03"], udp: true, history: nil),
            "🇯🇵 日本": ProxyNode(name: "🇯🇵 日本", type: "Selector", now: "Tokyo-01", all: ["Tokyo-01", "Japan-IPLC"], udp: true, history: nil),
            "🇸🇬 新加坡": ProxyNode(name: "🇸🇬 新加坡", type: "Selector", now: "Singapore-02", all: ["Singapore-02"], udp: true, history: nil),
            "💬 Ai平台": ProxyNode(name: "💬 Ai平台", type: "Selector", now: "🇺🇸 美国", all: ["🇺🇸 美国", "🇯🇵 日本"], udp: true, history: nil),
            "🌍 国外媒体": ProxyNode(name: "🌍 国外媒体", type: "Selector", now: "🚀 节点选择", all: ["🚀 节点选择", "🇭🇰 香港"], udp: true, history: nil),
            "🛑 全球拦截": ProxyNode(name: "🛑 全球拦截", type: "Selector", now: "REJECT", all: ["REJECT", "DIRECT"], udp: true, history: nil),
            "Tokyo-01": ProxyNode(name: "Tokyo-01", type: "AnyTLS", now: nil, all: nil, udp: true, history: [DelayHistoryPoint(time: "now", delay: 54)]),
            "Hong Kong-01": ProxyNode(name: "Hong Kong-01", type: "VLESS", now: nil, all: nil, udp: true, history: [DelayHistoryPoint(time: "now", delay: 38)]),
            "Singapore-02": ProxyNode(name: "Singapore-02", type: "Shadowsocks", now: nil, all: nil, udp: true, history: [DelayHistoryPoint(time: "now", delay: 142)]),
            "Japan-IPLC": ProxyNode(name: "Japan-IPLC", type: "Hysteria2", now: nil, all: nil, udp: true, history: [DelayHistoryPoint(time: "now", delay: 61)]),
            "US-West-03": ProxyNode(name: "US-West-03", type: "Trojan", now: nil, all: nil, udp: true, history: [DelayHistoryPoint(time: "now", delay: 168)]),
            "Tailscale": ProxyNode(name: "Tailscale", type: "Tailscale", now: nil, all: nil, udp: true, history: [DelayHistoryPoint(time: "now", delay: 46)]),
            "DIRECT": ProxyNode(name: "DIRECT", type: "Direct", now: nil, all: nil, udp: true, history: nil),
            "GLOBAL": ProxyNode(name: "GLOBAL", type: "Selector", now: "🚀 节点选择", all: ["🚀 节点选择", "DIRECT"], udp: true, history: nil)
        ]
        let nowISO = ISO8601DateFormatter().string(from: Date().addingTimeInterval(-14))
        let conns = ConnectionsSnapshot(
            downloadTotal: st.downloadTotal,
            uploadTotal: st.uploadTotal,
            memory: st.memory,
            connections: [
                makeConn(id: "c1", host: "moment.bytedance.com", port: "443", process: "WeChat", rule: "GEOIP", chain: ["DIRECT", "🎯 全球直连"], up: 2_900, down: 1_300, start: nowISO),
                makeConn(id: "c2", host: "api.openai.com", port: "443", process: "Cursor", rule: "RuleSet", rulePayload: "egresscope-demo2", chain: ["🇺🇸 [Amy] 美国 12", "🇺🇸 美国智能", "🇺🇸 美国", "🚀 节点选择", "💬 Ai平台"], up: 42_000, down: 18_500_000, start: nowISO),
                makeConn(id: "c3", host: "api.github.com", port: "443", process: "git-remote", rule: "RuleSet", rulePayload: "egresscope-demo1", chain: ["Tokyo-01", "🇯🇵 日本智能", "🇯🇵 日本"], up: 18_500, down: 240_000, start: nowISO),
                makeConn(id: "c4", host: "nas.tail8f21.ts.net", port: "443", process: "Safari", rule: "DOMAIN-SUFFIX", chain: ["Tailscale", "🌐 Tailscale"], up: 12_400, down: 520_000, start: nowISO),
                makeConn(id: "c5", host: "amp-api.apple.com", port: "443", process: "", rule: "RuleSet", rulePayload: "egresscope-demo3", chain: ["DIRECT", "🎯 全球直连", "🍎 苹果服务"], up: 6_700, down: 7_200, network: "udp", start: nowISO),
                makeConn(id: "c6", host: "generativelanguage.googleapis.com", port: "443", process: "Antigravity", rule: "RuleSet", rulePayload: "egresscope-demo2", chain: ["🇺🇸 [奶昔] USA Seattle 01", "🇺🇸 美国智能", "🇺🇸 美国", "🚀 节点选择", "💬 Ai平台"], up: 9_700, down: 1_280_000, start: nowISO),
                makeConn(id: "c7", host: "ws.chatgpt.com", port: "443", process: "Chrome", rule: "RuleSet", rulePayload: "egresscope-demo2", chain: ["🇺🇸 [Amy] 美国 12", "🇺🇸 美国智能", "🇺🇸 美国", "🚀 节点选择", "💬 Ai平台"], up: 5_400, down: 34_200, start: nowISO),
                makeConn(id: "c8", host: "a.nel.cloudflare.com", port: "443", process: "", rule: "Match", chain: ["Hong Kong-01", "🇭🇰 香港"], up: 1_800, down: 4_600, network: "udp", start: nowISO)
            ]
        )
        let demoRates: [String: ConnectionRateSample] = [
            "c2": ConnectionRateSample(upBytesPerSec: 38_400, downBytesPerSec: 1_280_000),
            "c6": ConnectionRateSample(upBytesPerSec: 12_600, downBytesPerSec: 318_000),
            "c4": ConnectionRateSample(upBytesPerSec: 8_200, downBytesPerSec: 94_500),
            "c1": .zero,
            "c3": .zero,
            "c5": .zero,
            "c7": .zero,
            "c8": .zero,
        ]
        let logs: [LogEntry] = [
            LogEntry(seq: 1, timestamp: Date().addingTimeInterval(-12), source: "daemon", level: "info", message: "started mihomo (pid=42102, tun=false, mixedPort=7890)"),
            LogEntry(seq: 2, timestamp: Date().addingTimeInterval(-9), source: "mihomo", level: "info", message: "RESTful API listening at: 127.0.0.1:9090"),
            LogEntry(seq: 3, timestamp: Date().addingTimeInterval(-5), source: "daemon", level: "info", message: "reloaded mihomo config (mode=rule, logLevel=info)"),
            LogEntry(seq: 4, timestamp: Date().addingTimeInterval(-2), source: "mihomo", level: "info", message: "[TCP] 127.0.0.1:58102 --> openrouter.ai:443 match Match using Proxy[Tokyo-01]")
        ]
        let demoRules = RulesWorkspace(
            customRules: [
                CustomRuleItem(id: "cr-1", enabled: true, content: "DOMAIN-SUFFIX,corp.example.com,🎯 全球直连", placement: "before", note: "内网直连", type: "DOMAIN-SUFFIX", payload: "corp.example.com", policy: "🎯 全球直连"),
                CustomRuleItem(id: "cr-2", enabled: true, content: "PROCESS-NAME,Cursor,🇺🇸 美国", placement: "before", note: "IDE 固定走美区", type: "PROCESS-NAME", payload: "Cursor", policy: "🇺🇸 美国"),
                CustomRuleItem(id: "cr-3", enabled: true, content: "DOMAIN-KEYWORD,ads-tracker,🛑 全球拦截", placement: "before", note: "屏蔽追踪", type: "DOMAIN-KEYWORD", payload: "ads-tracker", policy: "🛑 全球拦截"),
                CustomRuleItem(id: "cr-4", enabled: false, content: "IP-CIDR,198.51.100.0/24,DIRECT,no-resolve", placement: "after", note: "测试网段", type: "IP-CIDR", payload: "198.51.100.0/24", policy: "DIRECT", noResolve: true)
            ],
            ruleSets: [
                RuleSetItem(id: "rs-1", providerId: "egresscope-demo1", name: "美国域名", url: "https://rules.example.com/us.list", policy: "🇺🇸 美国", enabled: true, interval: 86400, behavior: "classical", format: "text"),
                RuleSetItem(id: "rs-2", providerId: "egresscope-demo2", name: "AI 平台", url: "https://rules.example.com/ai.list", policy: "💬 Ai平台", enabled: true, interval: 86400, behavior: "classical", format: "text"),
                RuleSetItem(id: "rs-3", providerId: "egresscope-demo3", name: "国内直连", url: "https://rules.example.com/cn.list", policy: "🎯 全球直连", enabled: true, interval: 86400, behavior: "classical", format: "text")
            ],
            availablePolicies: ["🚀 节点选择", "🎯 全球直连", "🛑 全球拦截", "🇺🇸 美国", "🇯🇵 日本", "💬 Ai平台", "🌐 Tailscale", "DIRECT", "REJECT"],
            fallbackRules: ["GEOIP,CN,🎯 全球直连", "MATCH,🐟 漏网之鱼"],
            summary: RulesSummary(customCount: 4, enabledCustomCount: 3, ruleSetCount: 3, enabledRuleSetCount: 3)
        )
        var statusWithRules = st
        statusWithRules.rulesSummary = demoRules.summary
        return AppState(
            previewTab: .overview,
            status: statusWithRules,
            profiles: [mainProfile, secondaryProfile, localProfile],
            activeProfileId: mainProfile.id,
            proxies: proxies,
            groupDelays: ["Tokyo-01": 54, "Hong Kong-01": 38, "Singapore-02": 142, "Japan-IPLC": 61, "US-West-03": 168, "Tailscale": 46, "🇺🇸 美国": 168, "🇭🇰 香港": 38, "🇯🇵 日本": 54, "🚀 节点选择": 168],
            connections: conns,
            connectionRates: demoRates,
            logs: logs,
            rulesWorkspace: demoRules,
            appMemoryBytes: 127_500_000
        )
    }

    private static func makeDisconnectedBannerState() -> AppState {
        let base = makeActiveDemoState()
        base.connected = false
        base.errorBanner = "拉取订阅失败（sub.example.net）：当前配置保持原可用版本不变"
        base.groupDelays["Tokyo-01"] = -1
        return base
    }

    private static func makeConn(id: String, host: String, port: String, process: String, rule: String, rulePayload: String = "", chain: [String], up: Int64, down: Int64, network: String = "tcp", start: String = "2026-11-19T18:45:00Z") -> ProxyConnection {
        ProxyConnection(
            id: id,
            metadata: ConnectionMetadata(
                network: network,
                type: process.isEmpty ? "Tun" : "HTTP",
                sourceIP: process.isEmpty ? "198.18.0.1" : "127.0.0.1",
                destinationIP: "",
                sourcePort: "58102",
                destinationPort: port,
                host: host,
                dnsMode: "normal",
                processPath: process.isEmpty ? "" : "/Applications/\(process).app",
                process: process,
                remoteDestination: ""
            ),
            upload: up,
            download: down,
            start: start,
            chains: chain,
            rule: rule,
            rulePayload: rulePayload
        )
    }
}

private struct MenuBarStripShowcaseView: View {
    let dark: Bool

    private struct SampleSlot: Identifiable {
        let id: String
        let title: String
        let style: MenuBarDisplayStyle
        let state: MenuBarVisualState
        let up: Int64
        let down: Int64
        let flag: String?
    }

    private let slots: [SampleSlot] = [
        SampleSlot(id: "s1", title: "图标 + 网速（默认）", style: .iconAndSpeed, state: .tunProxy(gateway: false), up: 128_400, down: 4_820_000, flag: nil),
        SampleSlot(id: "s2", title: "图标 + 国旗 + 网速", style: .iconFlagAndSpeed, state: .tunProxy(gateway: true), up: 24_600, down: 18_400_000, flag: "🇺🇸"),
        SampleSlot(id: "s3", title: "仅图标 · 网关", style: .iconOnly, state: .tunProxy(gateway: true), up: 0, down: 0, flag: nil),
        SampleSlot(id: "s4", title: "独立 Tailscale", style: .iconAndSpeed, state: .tailscaleOnly, up: 4_200, down: 61_500, flag: nil),
        SampleSlot(id: "s5", title: "已停止", style: .iconAndSpeed, state: .disconnected, up: 0, down: 0, flag: nil),
    ]

    var body: some View {
        let barBg = dark
            ? Color(nsColor: NSColor(srgbRed: 0.14, green: 0.15, blue: 0.18, alpha: 0.96))
            : Color(nsColor: NSColor(srgbRed: 0.92, green: 0.93, blue: 0.95, alpha: 0.96))
        let pillBg = dark ? Color.white.opacity(0.08) : Color.black.opacity(0.06)
        let fg = dark ? Color.white : Color.black

        VStack(alignment: .leading, spacing: 12) {
            Text(dark ? "macOS 顶部菜单栏效果预览 · 深色模式" : "macOS 顶部菜单栏效果预览 · 浅色模式")
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(EgressTheme.secondaryText)

            HStack(spacing: 10) {
                ForEach(slots) { slot in
                    let img = MenuBarStatusRenderer.renderImage(
                        style: slot.style,
                        visualState: slot.state,
                        upBytesPerSec: slot.up,
                        downBytesPerSec: slot.down,
                        flagBadge: slot.flag
                    )
                    VStack(spacing: 6) {
                        HStack(spacing: 0) {
                            if img.isTemplate {
                                Image(nsImage: img)
                                    .renderingMode(.template)
                                    .foregroundStyle(fg)
                            } else {
                                Image(nsImage: img)
                            }
                        }
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(pillBg, in: RoundedRectangle(cornerRadius: 6, style: .continuous))

                        Text(slot.title)
                            .font(.system(size: 9.5, weight: .medium))
                            .foregroundStyle(EgressTheme.secondaryText)
                            .fixedSize(horizontal: true, vertical: false)
                    }
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 10)
            .frame(maxWidth: .infinity)
            .background(barBg, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(EgressTheme.border, lineWidth: 1)
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
        .background(EgressTheme.canvas)
    }
}
