import Foundation

struct RuntimeInfo: Codable, Equatable {
    let pid: Int
    let ipcAddr: String
    let ipcToken: String
    var agentToken: String?
    let mode: String
    let privileged: Bool
    let startedAt: Date
}

struct HealthResponse: Codable {
    let ok: Bool
    let mode: String
    let privileged: Bool
    let pid: Int
}

struct TailscaleConfig: Codable, Equatable {
    var enabled: Bool
    var hostname: String
    var authKeyConfigured: Bool
    var controlUrl: String
    var exitNode: String
    var exitNodeAllowLan: Bool
    var acceptRoutes: Bool
    var acceptDns: Bool
    var ephemeral: Bool
    var defaultUpstream: String
    var extraRoutes: [String]

    enum CodingKeys: String, CodingKey {
        case enabled, hostname, authKeyConfigured, controlUrl, exitNode
        case exitNodeAllowLan, acceptRoutes, acceptDns, ephemeral, defaultUpstream, extraRoutes
    }

    init(
        enabled: Bool = false,
        hostname: String = "",
        authKeyConfigured: Bool = false,
        controlUrl: String = "",
        exitNode: String = "",
        exitNodeAllowLan: Bool = false,
        acceptRoutes: Bool = true,
        acceptDns: Bool = true,
        ephemeral: Bool = false,
        defaultUpstream: String = "",
        extraRoutes: [String] = []
    ) {
        self.enabled = enabled
        self.hostname = hostname
        self.authKeyConfigured = authKeyConfigured
        self.controlUrl = controlUrl
        self.exitNode = exitNode
        self.exitNodeAllowLan = exitNodeAllowLan
        self.acceptRoutes = acceptRoutes
        self.acceptDns = acceptDns
        self.ephemeral = ephemeral
        self.defaultUpstream = defaultUpstream
        self.extraRoutes = extraRoutes
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? false
        hostname = try c.decodeIfPresent(String.self, forKey: .hostname) ?? ""
        authKeyConfigured = try c.decodeIfPresent(Bool.self, forKey: .authKeyConfigured) ?? false
        controlUrl = try c.decodeIfPresent(String.self, forKey: .controlUrl) ?? ""
        exitNode = try c.decodeIfPresent(String.self, forKey: .exitNode) ?? ""
        exitNodeAllowLan = try c.decodeIfPresent(Bool.self, forKey: .exitNodeAllowLan) ?? false
        acceptRoutes = try c.decodeIfPresent(Bool.self, forKey: .acceptRoutes) ?? true
        acceptDns = try c.decodeIfPresent(Bool.self, forKey: .acceptDns) ?? true
        ephemeral = try c.decodeIfPresent(Bool.self, forKey: .ephemeral) ?? false
        defaultUpstream = try c.decodeIfPresent(String.self, forKey: .defaultUpstream) ?? ""
        extraRoutes = try c.decodeIfPresent([String].self, forKey: .extraRoutes) ?? []
    }

    static let `default` = TailscaleConfig()
}

struct TailscaleUpdateRequest: Encodable {
    var enabled: Bool
    var hostname: String
    var authKey: String?
    var clearAuthKey: Bool
    var controlUrl: String
    var exitNode: String
    var exitNodeAllowLan: Bool
    var acceptRoutes: Bool
    var acceptDns: Bool
    var ephemeral: Bool
    var defaultUpstream: String
    var extraRoutes: [String]
}

struct MeshPeer: Codable, Identifiable, Equatable {
    var id: String
    var name: String
    var dnsName: String
    var addrs: [String]
    var os: String
    var online: Bool
    var exitOption: Bool
    var isExitNode: Bool
    var lastSeen: String
    var keyExpiry: String
    var routes: [String]
    var rxBytes: Int64
    var txBytes: Int64

    enum CodingKeys: String, CodingKey {
        case id, name, dnsName, addrs, os, online, exitOption, isExitNode
        case lastSeen, keyExpiry, routes, rxBytes, txBytes
    }

    init(
        id: String,
        name: String,
        dnsName: String = "",
        addrs: [String] = [],
        os: String = "",
        online: Bool = false,
        exitOption: Bool = false,
        isExitNode: Bool = false,
        lastSeen: String = "",
        keyExpiry: String = "",
        routes: [String] = [],
        rxBytes: Int64 = 0,
        txBytes: Int64 = 0
    ) {
        self.id = id
        self.name = name
        self.dnsName = dnsName
        self.addrs = addrs
        self.os = os
        self.online = online
        self.exitOption = exitOption
        self.isExitNode = isExitNode
        self.lastSeen = lastSeen
        self.keyExpiry = keyExpiry
        self.routes = routes
        self.rxBytes = rxBytes
        self.txBytes = txBytes
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        dnsName = try c.decodeIfPresent(String.self, forKey: .dnsName) ?? ""
        addrs = try c.decodeIfPresent([String].self, forKey: .addrs) ?? []
        os = try c.decodeIfPresent(String.self, forKey: .os) ?? ""
        online = try c.decodeIfPresent(Bool.self, forKey: .online) ?? false
        exitOption = try c.decodeIfPresent(Bool.self, forKey: .exitOption) ?? false
        isExitNode = try c.decodeIfPresent(Bool.self, forKey: .isExitNode) ?? false
        lastSeen = try c.decodeIfPresent(String.self, forKey: .lastSeen) ?? ""
        keyExpiry = try c.decodeIfPresent(String.self, forKey: .keyExpiry) ?? ""
        routes = try c.decodeIfPresent([String].self, forKey: .routes) ?? []
        rxBytes = try c.decodeIfPresent(Int64.self, forKey: .rxBytes) ?? 0
        txBytes = try c.decodeIfPresent(Int64.self, forKey: .txBytes) ?? 0
    }

    var primaryIPv4: String? {
        addrs.first(where: { !$0.contains(":") }) ?? addrs.first
    }

    func displayName(in suffix: String) -> String {
        let cleanDNS = dnsName.trimmingCharacters(in: CharacterSet(charactersIn: "."))
        let cleanSuffix = suffix.trimmingCharacters(in: CharacterSet(charactersIn: "."))
        if !cleanDNS.isEmpty {
            if !cleanSuffix.isEmpty, cleanDNS.lowercased().hasSuffix("." + cleanSuffix.lowercased()) {
                let stripped = String(cleanDNS.dropLast(cleanSuffix.count + 1))
                if !stripped.isEmpty { return stripped }
            }
            if let first = cleanDNS.split(separator: ".").first, !first.isEmpty {
                return String(first)
            }
            return cleanDNS
        }
        return name.isEmpty ? id : name
    }
}

struct TailscalePingResult: Codable, Equatable {
    var target: String
    var latencyMs: Double
    var path: String
    var via: String
    var error: String

    enum CodingKeys: String, CodingKey {
        case target, latencyMs, path, via, error
    }

    init(target: String = "", latencyMs: Double = 0, path: String = "", via: String = "", error: String = "") {
        self.target = target
        self.latencyMs = latencyMs
        self.path = path
        self.via = via
        self.error = error
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        target = try c.decodeIfPresent(String.self, forKey: .target) ?? ""
        latencyMs = try c.decodeIfPresent(Double.self, forKey: .latencyMs) ?? 0
        path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        via = try c.decodeIfPresent(String.self, forKey: .via) ?? ""
        error = try c.decodeIfPresent(String.self, forKey: .error) ?? ""
    }
}

struct TailscaleRuntime: Codable, Equatable {
    var enabled: Bool
    var state: String
    var loginState: String
    var authUrl: String
    var loginError: String
    var tailnetName: String
    var magicDnsSuffix: String
    var hostname: String
    var effectiveUpstream: String
    var tailscaleIp: String
    var selfPeer: MeshPeer?
    var exitNode: String
    var peers: [MeshPeer]
    var onlineCount: Int
    var message: String
    var updatedAt: Date?

    enum CodingKeys: String, CodingKey {
        case enabled, state, loginState, authUrl, loginError, tailnetName, magicDnsSuffix
        case hostname, effectiveUpstream, tailscaleIp
        case selfPeer = "self"
        case exitNode, peers, onlineCount, message, updatedAt
    }

    init(
        enabled: Bool = false,
        state: String = "disabled",
        loginState: String = "",
        authUrl: String = "",
        loginError: String = "",
        tailnetName: String = "",
        magicDnsSuffix: String = "",
        hostname: String = "",
        effectiveUpstream: String = "DIRECT",
        tailscaleIp: String = "",
        selfPeer: MeshPeer? = nil,
        exitNode: String = "",
        peers: [MeshPeer] = [],
        onlineCount: Int = 0,
        message: String = "",
        updatedAt: Date? = nil
    ) {
        self.enabled = enabled
        self.state = state
        self.loginState = loginState
        self.authUrl = authUrl
        self.loginError = loginError
        self.tailnetName = tailnetName
        self.magicDnsSuffix = magicDnsSuffix
        self.hostname = hostname
        self.effectiveUpstream = effectiveUpstream
        self.tailscaleIp = tailscaleIp
        self.selfPeer = selfPeer
        self.exitNode = exitNode
        self.peers = peers
        self.onlineCount = onlineCount
        self.message = message
        self.updatedAt = updatedAt
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? false
        state = try c.decodeIfPresent(String.self, forKey: .state) ?? "disabled"
        loginState = try c.decodeIfPresent(String.self, forKey: .loginState) ?? ""
        authUrl = try c.decodeIfPresent(String.self, forKey: .authUrl) ?? ""
        loginError = try c.decodeIfPresent(String.self, forKey: .loginError) ?? ""
        tailnetName = try c.decodeIfPresent(String.self, forKey: .tailnetName) ?? ""
        magicDnsSuffix = try c.decodeIfPresent(String.self, forKey: .magicDnsSuffix) ?? ""
        hostname = try c.decodeIfPresent(String.self, forKey: .hostname) ?? ""
        effectiveUpstream = try c.decodeIfPresent(String.self, forKey: .effectiveUpstream) ?? "DIRECT"
        tailscaleIp = try c.decodeIfPresent(String.self, forKey: .tailscaleIp) ?? ""
        selfPeer = try c.decodeIfPresent(MeshPeer.self, forKey: .selfPeer)
        exitNode = try c.decodeIfPresent(String.self, forKey: .exitNode) ?? ""
        peers = try c.decodeIfPresent([MeshPeer].self, forKey: .peers) ?? []
        onlineCount = try c.decodeIfPresent(Int.self, forKey: .onlineCount) ?? 0
        message = try c.decodeIfPresent(String.self, forKey: .message) ?? ""
        updatedAt = try c.decodeIfPresent(Date.self, forKey: .updatedAt)
    }

    static let empty = TailscaleRuntime()
}

struct EgressInfo: Codable, Equatable {
    var ip: String
    var country: String
    var countryCode: String
    var region: String
    var city: String
    var org: String
    var asn: String
    var ispType: String
    var viaProxy: Bool
    var checkedAt: Date?
    var error: String

    enum CodingKeys: String, CodingKey {
        case ip, country, countryCode, region, city, org, asn, ispType, viaProxy, checkedAt, error
    }

    init(
        ip: String = "",
        country: String = "",
        countryCode: String = "",
        region: String = "",
        city: String = "",
        org: String = "",
        asn: String = "",
        ispType: String = "",
        viaProxy: Bool = false,
        checkedAt: Date? = nil,
        error: String = ""
    ) {
        self.ip = ip
        self.country = country
        self.countryCode = countryCode
        self.region = region
        self.city = city
        self.org = org
        self.asn = asn
        self.ispType = ispType
        self.viaProxy = viaProxy
        self.checkedAt = checkedAt
        self.error = error
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        ip = try c.decodeIfPresent(String.self, forKey: .ip) ?? ""
        country = try c.decodeIfPresent(String.self, forKey: .country) ?? ""
        countryCode = try c.decodeIfPresent(String.self, forKey: .countryCode) ?? ""
        region = try c.decodeIfPresent(String.self, forKey: .region) ?? ""
        city = try c.decodeIfPresent(String.self, forKey: .city) ?? ""
        org = try c.decodeIfPresent(String.self, forKey: .org) ?? ""
        asn = try c.decodeIfPresent(String.self, forKey: .asn) ?? ""
        ispType = try c.decodeIfPresent(String.self, forKey: .ispType) ?? ""
        viaProxy = try c.decodeIfPresent(Bool.self, forKey: .viaProxy) ?? false
        checkedAt = try c.decodeIfPresent(Date.self, forKey: .checkedAt)
        error = try c.decodeIfPresent(String.self, forKey: .error) ?? ""
    }
}

struct ServiceProbe: Codable, Identifiable, Equatable {
    var id: String
    var name: String
    var url: String
    var delayMs: Int
    var ok: Bool
    var error: String

    enum CodingKeys: String, CodingKey {
        case id, name, url, delayMs, ok, error
    }

    init(id: String, name: String, url: String = "", delayMs: Int = 0, ok: Bool = false, error: String = "") {
        self.id = id
        self.name = name
        self.url = url
        self.delayMs = delayMs
        self.ok = ok
        self.error = error
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
        delayMs = try c.decodeIfPresent(Int.self, forKey: .delayMs) ?? 0
        ok = try c.decodeIfPresent(Bool.self, forKey: .ok) ?? false
        error = try c.decodeIfPresent(String.self, forKey: .error) ?? ""
    }
}

struct ServiceProbesSnapshot: Codable, Equatable {
    var services: [ServiceProbe]
    var checkedAt: Date?

    enum CodingKeys: String, CodingKey {
        case services, checkedAt
    }

    init(services: [ServiceProbe] = [], checkedAt: Date? = nil) {
        self.services = services
        self.checkedAt = checkedAt
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        services = try c.decodeIfPresent([ServiceProbe].self, forKey: .services) ?? []
        checkedAt = try c.decodeIfPresent(Date.self, forKey: .checkedAt)
    }
}

struct Profile: Codable, Identifiable, Equatable {
    let id: String
    var name: String
    var url: String
    var updatedAt: Date
    var nodeCount: Int
    var upload: Int64
    var download: Int64
    var total: Int64
    var expire: Int64
    var rawFile: String
    var kind: String?
    var sourceHint: String?

    enum CodingKeys: String, CodingKey {
        case id, name, url, updatedAt, nodeCount, upload, download, total, expire, rawFile, kind, sourceHint
    }

    init(
        id: String,
        name: String,
        url: String,
        updatedAt: Date,
        nodeCount: Int,
        upload: Int64,
        download: Int64,
        total: Int64,
        expire: Int64,
        rawFile: String,
        kind: String? = nil,
        sourceHint: String? = nil
    ) {
        self.id = id
        self.name = name
        self.url = url
        self.updatedAt = updatedAt
        self.nodeCount = nodeCount
        self.upload = upload
        self.download = download
        self.total = total
        self.expire = expire
        self.rawFile = rawFile
        self.kind = kind
        self.sourceHint = sourceHint
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
        updatedAt = try c.decodeIfPresent(Date.self, forKey: .updatedAt) ?? Date()
        nodeCount = try c.decodeIfPresent(Int.self, forKey: .nodeCount) ?? 0
        upload = try c.decodeIfPresent(Int64.self, forKey: .upload) ?? 0
        download = try c.decodeIfPresent(Int64.self, forKey: .download) ?? 0
        total = try c.decodeIfPresent(Int64.self, forKey: .total) ?? 0
        expire = try c.decodeIfPresent(Int64.self, forKey: .expire) ?? 0
        rawFile = try c.decodeIfPresent(String.self, forKey: .rawFile) ?? ""
        kind = try c.decodeIfPresent(String.self, forKey: .kind)
        sourceHint = try c.decodeIfPresent(String.self, forKey: .sourceHint)
    }

    var isLocalYAML: Bool {
        kind == "local_yaml" || url.isEmpty
    }

    var usedBytes: Int64 {
        max(0, upload) + max(0, download)
    }
}

struct ProfilesResponse: Codable {
    let activeProfileId: String
    let activeProfileIds: [String]
    let profiles: [Profile]

    enum CodingKeys: String, CodingKey {
        case activeProfileId, activeProfileIds, profiles
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let legacyId = try c.decodeIfPresent(String.self, forKey: .activeProfileId) ?? ""
        let decodedIds = try c.decodeIfPresent([String].self, forKey: .activeProfileIds) ?? []
        let effectiveIds = decodedIds.isEmpty ? (legacyId.isEmpty ? [] : [legacyId]) : decodedIds
        activeProfileIds = effectiveIds
        activeProfileId = legacyId.isEmpty ? (effectiveIds.first ?? "") : legacyId
        profiles = try c.decodeIfPresent([Profile].self, forKey: .profiles) ?? []
    }
}

struct AgentAccessConfig: Codable, Equatable {
    var enabled: Bool
    var allowHighRisk: Bool
    var autoRollback: Bool

    enum CodingKeys: String, CodingKey {
        case enabled, allowHighRisk, autoRollback
    }

    init(
        enabled: Bool = true,
        allowHighRisk: Bool = false,
        autoRollback: Bool = true
    ) {
        self.enabled = enabled
        self.allowHighRisk = allowHighRisk
        self.autoRollback = autoRollback
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? true
        allowHighRisk = try c.decodeIfPresent(Bool.self, forKey: .allowHighRisk) ?? false
        autoRollback = try c.decodeIfPresent(Bool.self, forKey: .autoRollback) ?? true
    }

    static let `default` = AgentAccessConfig()
}

struct Settings: Codable, Equatable {
    var proxyEnabled: Bool
    var mode: String
    var mixedPort: Int
    var allowLan: Bool
    var systemProxy: Bool
    var tunEnabled: Bool
    var tunStack: String
    var gatewayMode: Bool
    var logLevel: String
    var controllerAddr: String
    var geoAutoUpdate: Bool
    var geoUpdateInterval: Int
    var tailscale: TailscaleConfig
    var agent: AgentAccessConfig

    enum CodingKeys: String, CodingKey {
        case proxyEnabled, mode, mixedPort, allowLan, systemProxy, tunEnabled, tunStack, gatewayMode, logLevel, controllerAddr
        case geoAutoUpdate, geoUpdateInterval, tailscale, agent
    }

    init(
        proxyEnabled: Bool = false,
        mode: String,
        mixedPort: Int,
        allowLan: Bool,
        systemProxy: Bool,
        tunEnabled: Bool,
        tunStack: String,
        gatewayMode: Bool = false,
        logLevel: String,
        controllerAddr: String,
        geoAutoUpdate: Bool = true,
        geoUpdateInterval: Int = 24,
        tailscale: TailscaleConfig = .default,
        agent: AgentAccessConfig = .default
    ) {
        self.proxyEnabled = proxyEnabled
        self.mode = mode
        self.mixedPort = mixedPort
        self.allowLan = allowLan
        self.systemProxy = systemProxy
        self.tunEnabled = tunEnabled
        self.tunStack = tunStack
        self.gatewayMode = gatewayMode
        self.logLevel = logLevel
        self.controllerAddr = controllerAddr
        self.geoAutoUpdate = geoAutoUpdate
        self.geoUpdateInterval = geoUpdateInterval
        self.tailscale = tailscale
        self.agent = agent
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        proxyEnabled = try c.decodeIfPresent(Bool.self, forKey: .proxyEnabled) ?? false
        mode = try c.decodeIfPresent(String.self, forKey: .mode) ?? "rule"
        mixedPort = try c.decodeIfPresent(Int.self, forKey: .mixedPort) ?? 7890
        allowLan = try c.decodeIfPresent(Bool.self, forKey: .allowLan) ?? false
        systemProxy = try c.decodeIfPresent(Bool.self, forKey: .systemProxy) ?? false
        tunEnabled = try c.decodeIfPresent(Bool.self, forKey: .tunEnabled) ?? false
        tunStack = try c.decodeIfPresent(String.self, forKey: .tunStack) ?? "mixed"
        gatewayMode = try c.decodeIfPresent(Bool.self, forKey: .gatewayMode) ?? false
        logLevel = try c.decodeIfPresent(String.self, forKey: .logLevel) ?? "info"
        controllerAddr = try c.decodeIfPresent(String.self, forKey: .controllerAddr) ?? "127.0.0.1:9090"
        geoAutoUpdate = try c.decodeIfPresent(Bool.self, forKey: .geoAutoUpdate) ?? true
        geoUpdateInterval = try c.decodeIfPresent(Int.self, forKey: .geoUpdateInterval) ?? 24
        tailscale = try c.decodeIfPresent(TailscaleConfig.self, forKey: .tailscale) ?? .default
        agent = try c.decodeIfPresent(AgentAccessConfig.self, forKey: .agent) ?? .default
    }

    static let `default` = Settings(
        proxyEnabled: false,
        mode: "rule",
        mixedPort: 7890,
        allowLan: false,
        systemProxy: false,
        tunEnabled: false,
        tunStack: "mixed",
        logLevel: "info",
        controllerAddr: "127.0.0.1:9090",
        geoAutoUpdate: true,
        geoUpdateInterval: 24
    )
}

struct GeoIPStatus: Codable, Equatable {
    var available: Bool
    var fileName: String
    var path: String
    var size: Int64
    var updatedAt: Date?
    var source: String
    var geoAutoUpdate: Bool
    var geoUpdateInterval: Int

    enum CodingKeys: String, CodingKey {
        case available, fileName, path, size, updatedAt, source, geoAutoUpdate, geoUpdateInterval
    }

    init(
        available: Bool = false,
        fileName: String = "geoip.metadb",
        path: String = "",
        size: Int64 = 0,
        updatedAt: Date? = nil,
        source: String = "MetaCubeX/meta-rules-dat",
        geoAutoUpdate: Bool = true,
        geoUpdateInterval: Int = 24
    ) {
        self.available = available
        self.fileName = fileName
        self.path = path
        self.size = size
        self.updatedAt = updatedAt
        self.source = source
        self.geoAutoUpdate = geoAutoUpdate
        self.geoUpdateInterval = geoUpdateInterval
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        available = try c.decodeIfPresent(Bool.self, forKey: .available) ?? false
        fileName = try c.decodeIfPresent(String.self, forKey: .fileName) ?? "geoip.metadb"
        path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        updatedAt = try c.decodeIfPresent(Date.self, forKey: .updatedAt)
        source = try c.decodeIfPresent(String.self, forKey: .source) ?? "MetaCubeX/meta-rules-dat"
        geoAutoUpdate = try c.decodeIfPresent(Bool.self, forKey: .geoAutoUpdate) ?? true
        geoUpdateInterval = try c.decodeIfPresent(Int.self, forKey: .geoUpdateInterval) ?? 24
    }

    static let empty = GeoIPStatus()
}

struct TrafficSample: Codable, Identifiable, Equatable {
    var id: Date { timestamp }
    let up: Int64
    let down: Int64
    let timestamp: Date
}

struct DaemonStatus: Codable, Equatable {
    var running: Bool
    var proxyRunning: Bool
    var mode: String
    var privileged: Bool
    var serviceInstalled: Bool
    var serviceLoaded: Bool
    var daemonVersion: String
    var daemonPid: Int
    var corePid: Int
    var coreVersion: String
    var lastError: String
    var settings: Settings
    var activeProfile: Profile?
    var activeProfileIds: [String]
    var activeProfiles: [Profile]
    var traffic: TrafficSample
    var trafficHistory: [TrafficSample]
    var memory: Int64
    var uploadTotal: Int64
    var downloadTotal: Int64
    var activeConnections: Int
    var sysproxyServices: [String]
    var tunInterfaceActive: Bool
    var tunDevice: String
    var tunScope: String
    var gatewayActive: Bool
    var externalTailscaleDetected: Bool
    var externalTailscaleIface: String
    var geoip: GeoIPStatus
    var coreStartedAt: Date?
    var lanIp: String
    var tailscale: TailscaleRuntime
    var rulesSummary: RulesSummary
    var egress: EgressInfo?
    var services: ServiceProbesSnapshot?

    enum CodingKeys: String, CodingKey {
        case running, proxyRunning, mode, privileged, serviceInstalled, serviceLoaded, daemonVersion, daemonPid, corePid
        case coreVersion, coreStartedAt, lastError, settings, activeProfile, activeProfileIds, activeProfiles, traffic, trafficHistory
        case memory, uploadTotal, downloadTotal, activeConnections, sysproxyServices, tunInterfaceActive, tunDevice, tunScope, gatewayActive
        case externalTailscaleDetected, externalTailscaleIface, geoip
        case lanIp, tailscale, rulesSummary, egress, services
    }

    init(
        running: Bool,
        proxyRunning: Bool? = nil,
        mode: String,
        privileged: Bool,
        serviceInstalled: Bool,
        serviceLoaded: Bool,
        daemonVersion: String = "",
        daemonPid: Int,
        corePid: Int,
        coreVersion: String,
        lastError: String,
        settings: Settings,
        activeProfile: Profile?,
        activeProfileIds: [String]? = nil,
        activeProfiles: [Profile]? = nil,
        traffic: TrafficSample,
        trafficHistory: [TrafficSample],
        memory: Int64,
        uploadTotal: Int64,
        downloadTotal: Int64,
        activeConnections: Int = 0,
        sysproxyServices: [String],
        tunInterfaceActive: Bool,
        tunDevice: String = "",
        tunScope: String = "none",
        gatewayActive: Bool = false,
        externalTailscaleDetected: Bool = false,
        externalTailscaleIface: String = "",
        geoip: GeoIPStatus = .empty,
        coreStartedAt: Date? = nil,
        lanIp: String = "",
        tailscale: TailscaleRuntime = .empty,
        rulesSummary: RulesSummary = .empty,
        egress: EgressInfo? = nil,
        services: ServiceProbesSnapshot? = nil
    ) {
        self.running = running
        self.proxyRunning = proxyRunning ?? (running && settings.proxyEnabled)
        self.mode = mode
        self.privileged = privileged
        self.serviceInstalled = serviceInstalled
        self.serviceLoaded = serviceLoaded
        self.daemonVersion = daemonVersion
        self.daemonPid = daemonPid
        self.corePid = corePid
        self.coreVersion = coreVersion
        self.lastError = lastError
        self.settings = settings
        self.activeProfile = activeProfile
        let resolvedActiveProfiles = activeProfiles ?? (activeProfile.map { [$0] } ?? [])
        self.activeProfiles = resolvedActiveProfiles
        self.activeProfileIds = activeProfileIds ?? resolvedActiveProfiles.map(\.id)
        self.traffic = traffic
        self.trafficHistory = trafficHistory
        self.memory = memory
        self.uploadTotal = uploadTotal
        self.downloadTotal = downloadTotal
        self.activeConnections = activeConnections
        self.sysproxyServices = sysproxyServices
        self.tunInterfaceActive = tunInterfaceActive
        self.tunDevice = tunDevice
        self.tunScope = tunScope
        self.gatewayActive = gatewayActive
        self.externalTailscaleDetected = externalTailscaleDetected
        self.externalTailscaleIface = externalTailscaleIface
        self.geoip = geoip
        self.coreStartedAt = coreStartedAt
        self.lanIp = lanIp
        self.tailscale = tailscale
        self.rulesSummary = rulesSummary
        self.egress = egress
        self.services = services
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        running = try c.decodeIfPresent(Bool.self, forKey: .running) ?? false
        let decodedSettings = try c.decodeIfPresent(Settings.self, forKey: .settings) ?? .default
        proxyRunning = try c.decodeIfPresent(Bool.self, forKey: .proxyRunning) ?? (running && decodedSettings.proxyEnabled)
        mode = try c.decodeIfPresent(String.self, forKey: .mode) ?? "user"
        privileged = try c.decodeIfPresent(Bool.self, forKey: .privileged) ?? false
        serviceInstalled = try c.decodeIfPresent(Bool.self, forKey: .serviceInstalled) ?? false
        serviceLoaded = try c.decodeIfPresent(Bool.self, forKey: .serviceLoaded) ?? false
        daemonVersion = try c.decodeIfPresent(String.self, forKey: .daemonVersion) ?? ""
        daemonPid = try c.decodeIfPresent(Int.self, forKey: .daemonPid) ?? 0
        corePid = try c.decodeIfPresent(Int.self, forKey: .corePid) ?? 0
        coreVersion = try c.decodeIfPresent(String.self, forKey: .coreVersion) ?? ""
        coreStartedAt = try c.decodeIfPresent(Date.self, forKey: .coreStartedAt)
        lastError = try c.decodeIfPresent(String.self, forKey: .lastError) ?? ""
        settings = decodedSettings
        activeProfile = try c.decodeIfPresent(Profile.self, forKey: .activeProfile)
        let decodedProfiles = try c.decodeIfPresent([Profile].self, forKey: .activeProfiles) ?? []
        let decodedIds = try c.decodeIfPresent([String].self, forKey: .activeProfileIds) ?? []
        if !decodedProfiles.isEmpty {
            activeProfiles = decodedProfiles
        } else if let activeProfile {
            activeProfiles = [activeProfile]
        } else {
            activeProfiles = []
        }
        if !decodedIds.isEmpty {
            activeProfileIds = decodedIds
        } else {
            activeProfileIds = activeProfiles.map(\.id)
        }
        traffic = try c.decodeIfPresent(TrafficSample.self, forKey: .traffic) ?? TrafficSample(up: 0, down: 0, timestamp: Date())
        trafficHistory = try c.decodeIfPresent([TrafficSample].self, forKey: .trafficHistory) ?? []
        memory = try c.decodeIfPresent(Int64.self, forKey: .memory) ?? 0
        uploadTotal = try c.decodeIfPresent(Int64.self, forKey: .uploadTotal) ?? 0
        downloadTotal = try c.decodeIfPresent(Int64.self, forKey: .downloadTotal) ?? 0
        activeConnections = try c.decodeIfPresent(Int.self, forKey: .activeConnections) ?? 0
        sysproxyServices = try c.decodeIfPresent([String].self, forKey: .sysproxyServices) ?? []
        tunInterfaceActive = try c.decodeIfPresent(Bool.self, forKey: .tunInterfaceActive) ?? false
        tunDevice = try c.decodeIfPresent(String.self, forKey: .tunDevice) ?? ""
        tunScope = try c.decodeIfPresent(String.self, forKey: .tunScope) ?? "none"
        gatewayActive = try c.decodeIfPresent(Bool.self, forKey: .gatewayActive) ?? false
        externalTailscaleDetected = try c.decodeIfPresent(Bool.self, forKey: .externalTailscaleDetected) ?? false
        externalTailscaleIface = try c.decodeIfPresent(String.self, forKey: .externalTailscaleIface) ?? ""
        geoip = try c.decodeIfPresent(GeoIPStatus.self, forKey: .geoip) ?? .empty
        lanIp = try c.decodeIfPresent(String.self, forKey: .lanIp) ?? ""
        tailscale = try c.decodeIfPresent(TailscaleRuntime.self, forKey: .tailscale) ?? .empty
        rulesSummary = try c.decodeIfPresent(RulesSummary.self, forKey: .rulesSummary) ?? .empty
        egress = try c.decodeIfPresent(EgressInfo.self, forKey: .egress)
        services = try c.decodeIfPresent(ServiceProbesSnapshot.self, forKey: .services)
    }

    static let empty = DaemonStatus(
        running: false,
        mode: "user",
        privileged: false,
        serviceInstalled: false,
        serviceLoaded: false,
        daemonPid: 0,
        corePid: 0,
        coreVersion: "",
        lastError: "",
        settings: .default,
        activeProfile: nil,
        traffic: TrafficSample(up: 0, down: 0, timestamp: Date()),
        trafficHistory: [],
        memory: 0,
        uploadTotal: 0,
        downloadTotal: 0,
        sysproxyServices: [],
        tunInterfaceActive: false,
        geoip: .empty
    )

    var effectiveActiveProfiles: [Profile] {
        if !activeProfiles.isEmpty { return activeProfiles }
        return activeProfile.map { [$0] } ?? []
    }

    var hasActiveProfile: Bool {
        !effectiveActiveProfiles.isEmpty || !activeProfileIds.isEmpty
    }

    var activeTotalNodeCount: Int {
        effectiveActiveProfiles.reduce(0) { $0 + $1.nodeCount }
    }

    var activeProfileSummaryTitle: String {
        let list = effectiveActiveProfiles
        if list.isEmpty { return "未启用配置" }
        if list.count == 1 { return list[0].name }
        return "混合节点池 · \(list.count) 个订阅"
    }
}

struct DelayHistoryPoint: Codable, Equatable {
    let time: String
    let delay: Int
}

struct ProxyNode: Codable, Identifiable, Equatable {
    var id: String { name }
    let name: String
    let type: String
    let now: String?
    let all: [String]?
    let udp: Bool?
    let history: [DelayHistoryPoint]?

    var isGroup: Bool {
        !(all?.isEmpty ?? true)
    }

    var latestDelay: Int? {
        history?.last?.delay
    }
}

struct ProxiesResponse: Codable {
    let proxies: [String: ProxyNode]
}

struct ConnectionMetadata: Codable, Equatable {
    let network: String
    let type: String
    let sourceIP: String
    let destinationIP: String
    let sourcePort: String
    let destinationPort: String
    let host: String
    let dnsMode: String
    let processPath: String
    let process: String
    let remoteDestination: String

    enum CodingKeys: String, CodingKey {
        case network, type, sourceIP, destinationIP, sourcePort, destinationPort
        case host, dnsMode, processPath, process, remoteDestination
    }

    init(
        network: String = "",
        type: String = "",
        sourceIP: String = "",
        destinationIP: String = "",
        sourcePort: String = "",
        destinationPort: String = "",
        host: String = "",
        dnsMode: String = "",
        processPath: String = "",
        process: String = "",
        remoteDestination: String = ""
    ) {
        self.network = network
        self.type = type
        self.sourceIP = sourceIP
        self.destinationIP = destinationIP
        self.sourcePort = sourcePort
        self.destinationPort = destinationPort
        self.host = host
        self.dnsMode = dnsMode
        self.processPath = processPath
        self.process = process
        self.remoteDestination = remoteDestination
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        network = try c.decodeIfPresent(String.self, forKey: .network) ?? ""
        type = try c.decodeIfPresent(String.self, forKey: .type) ?? ""
        sourceIP = try c.decodeIfPresent(String.self, forKey: .sourceIP) ?? ""
        destinationIP = try c.decodeIfPresent(String.self, forKey: .destinationIP) ?? ""
        sourcePort = try c.decodeIfPresent(String.self, forKey: .sourcePort) ?? ""
        destinationPort = try c.decodeIfPresent(String.self, forKey: .destinationPort) ?? ""
        host = try c.decodeIfPresent(String.self, forKey: .host) ?? ""
        dnsMode = try c.decodeIfPresent(String.self, forKey: .dnsMode) ?? ""
        processPath = try c.decodeIfPresent(String.self, forKey: .processPath) ?? ""
        process = try c.decodeIfPresent(String.self, forKey: .process) ?? ""
        remoteDestination = try c.decodeIfPresent(String.self, forKey: .remoteDestination) ?? ""
    }

    var displayHost: String {
        if !host.isEmpty { return host }
        if !remoteDestination.isEmpty { return remoteDestination }
        if !destinationIP.isEmpty { return destinationIP }
        return "-"
    }

    var displayProcess: String {
        if !process.isEmpty { return process }
        if !processPath.isEmpty {
            return URL(fileURLWithPath: processPath).lastPathComponent
        }
        return "-"
    }
}

struct ProxyConnection: Codable, Identifiable, Equatable {
    let id: String
    let metadata: ConnectionMetadata
    let upload: Int64
    let download: Int64
    let start: String
    let chains: [String]
    let rule: String
    let rulePayload: String

    enum CodingKeys: String, CodingKey {
        case id, metadata, upload, download, start, chains, rule, rulePayload
    }

    init(
        id: String,
        metadata: ConnectionMetadata,
        upload: Int64,
        download: Int64,
        start: String,
        chains: [String],
        rule: String,
        rulePayload: String
    ) {
        self.id = id
        self.metadata = metadata
        self.upload = upload
        self.download = download
        self.start = start
        self.chains = chains
        self.rule = rule
        self.rulePayload = rulePayload
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? UUID().uuidString
        metadata = try c.decodeIfPresent(ConnectionMetadata.self, forKey: .metadata) ?? ConnectionMetadata()
        upload = try c.decodeIfPresent(Int64.self, forKey: .upload) ?? 0
        download = try c.decodeIfPresent(Int64.self, forKey: .download) ?? 0
        start = try c.decodeIfPresent(String.self, forKey: .start) ?? ""
        chains = try c.decodeIfPresent([String].self, forKey: .chains) ?? []
        rule = try c.decodeIfPresent(String.self, forKey: .rule) ?? ""
        rulePayload = try c.decodeIfPresent(String.self, forKey: .rulePayload) ?? ""
    }

    var leafOutbound: String {
        chains.first?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    var entryPolicy: String {
        chains.last?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    var isDirect: Bool {
        let leaf = leafOutbound.uppercased()
        return leaf == "DIRECT" || leaf.contains("直连")
    }

    var isReject: Bool {
        let leaf = leafOutbound.uppercased()
        return leaf == "REJECT" || leaf == "REJECT-DROP" || leaf.contains("拦截")
    }
}

struct ConnectionRateSample: Equatable, Sendable {
    let upBytesPerSec: Int64
    let downBytesPerSec: Int64

    var totalBytesPerSec: Int64 { upBytesPerSec + downBytesPerSec }

    static let zero = ConnectionRateSample(upBytesPerSec: 0, downBytesPerSec: 0)
}

enum ConnectionSortKey: String, CaseIterable, Identifiable, Sendable {
    case speed = "speed"
    case totalTraffic = "total"
    case download = "download"
    case upload = "upload"
    case time = "time"
    case host = "host"

    var id: String { rawValue }

    var title: String {
        switch self {
        case .speed: return "实时速率"
        case .totalTraffic: return "累计流量"
        case .download: return "累计下载"
        case .upload: return "累计上传"
        case .time: return "连接时间"
        case .host: return "目标域名"
        }
    }

    var defaultDescending: Bool {
        self != .host
    }
}

enum ConnectionScopeFilter: String, CaseIterable, Identifiable, Sendable {
    case all = "all"
    case active = "active"
    case proxy = "proxy"
    case direct = "direct"

    var id: String { rawValue }

    var title: String {
        switch self {
        case .all: return "全部"
        case .active: return "活跃"
        case .proxy: return "代理"
        case .direct: return "直连"
        }
    }
}

enum ConnectionRateTracker {
    private static let lock = NSLock()
    private static let isoFractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    private static let isoStandard: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    static func parseStartDate(_ iso: String) -> Date? {
        let trimmed = iso.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        lock.lock()
        defer { lock.unlock() }
        return isoFractional.date(from: trimmed) ?? isoStandard.date(from: trimmed)
    }

    static func computeRates(
        previousTotals: [String: (up: Int64, down: Int64)],
        previousAt: Date?,
        snapshot: ConnectionsSnapshot,
        now: Date = Date()
    ) -> (rates: [String: ConnectionRateSample], nextTotals: [String: (up: Int64, down: Int64)]) {
        var nextTotals: [String: (up: Int64, down: Int64)] = Dictionary(minimumCapacity: snapshot.connections.count)
        var rates: [String: ConnectionRateSample] = Dictionary(minimumCapacity: snapshot.connections.count)

        let validDelta: TimeInterval? = {
            guard let prevAt = previousAt else { return nil }
            let dt = now.timeIntervalSince(prevAt)
            return (dt >= 0.2 && dt <= 12.0) ? dt : nil
        }()

        for conn in snapshot.connections {
            nextTotals[conn.id] = (up: conn.upload, down: conn.download)

            guard let dt = validDelta, let prevAt = previousAt else {
                rates[conn.id] = .zero
                continue
            }

            if let prev = previousTotals[conn.id] {
                let dUp = max(0, conn.upload - prev.up)
                let dDown = max(0, conn.download - prev.down)
                let upRate = Int64((Double(dUp) / dt).rounded())
                let downRate = Int64((Double(dDown) / dt).rounded())
                rates[conn.id] = ConnectionRateSample(upBytesPerSec: upRate, downBytesPerSec: downRate)
            } else if let start = parseStartDate(conn.start), start >= prevAt {
                let elapsed = max(0.25, min(dt, now.timeIntervalSince(start)))
                let upRate = Int64((Double(max(0, conn.upload)) / elapsed).rounded())
                let downRate = Int64((Double(max(0, conn.download)) / elapsed).rounded())
                rates[conn.id] = ConnectionRateSample(upBytesPerSec: upRate, downBytesPerSec: downRate)
            } else {
                rates[conn.id] = .zero
            }
        }

        return (rates, nextTotals)
    }

    static func sortConnections(
        _ connections: [ProxyConnection],
        rates: [String: ConnectionRateSample],
        key: ConnectionSortKey,
        descending: Bool
    ) -> [ProxyConnection] {
        var startEpochs: [String: TimeInterval] = [:]
        if key == .time || key == .speed || key == .totalTraffic {
            startEpochs.reserveCapacity(connections.count)
            for conn in connections {
                startEpochs[conn.id] = parseStartDate(conn.start)?.timeIntervalSince1970 ?? 0
            }
        }

        return connections.sorted { lhs, rhs in
            let primary: ComparisonResult = {
                switch key {
                case .speed:
                    let l = rates[lhs.id]?.totalBytesPerSec ?? 0
                    let r = rates[rhs.id]?.totalBytesPerSec ?? 0
                    if l != r { return l < r ? .orderedAscending : .orderedDescending }
                    let lDown = rates[lhs.id]?.downBytesPerSec ?? 0
                    let rDown = rates[rhs.id]?.downBytesPerSec ?? 0
                    if lDown != rDown { return lDown < rDown ? .orderedAscending : .orderedDescending }
                    return .orderedSame
                case .totalTraffic:
                    let l = lhs.download + lhs.upload
                    let r = rhs.download + rhs.upload
                    return l == r ? .orderedSame : (l < r ? .orderedAscending : .orderedDescending)
                case .download:
                    return lhs.download == rhs.download ? .orderedSame : (lhs.download < rhs.download ? .orderedAscending : .orderedDescending)
                case .upload:
                    return lhs.upload == rhs.upload ? .orderedSame : (lhs.upload < rhs.upload ? .orderedAscending : .orderedDescending)
                case .time:
                    let l = startEpochs[lhs.id] ?? 0
                    let r = startEpochs[rhs.id] ?? 0
                    return l == r ? .orderedSame : (l < r ? .orderedAscending : .orderedDescending)
                case .host:
                    return lhs.metadata.displayHost.localizedCaseInsensitiveCompare(rhs.metadata.displayHost)
                }
            }()

            if primary != .orderedSame {
                return descending ? (primary == .orderedDescending) : (primary == .orderedAscending)
            }

            // Deterministic tie-breakers so idle 0 B/s rows stay stable across 1s ticks.
            let lTotal = lhs.download + lhs.upload
            let rTotal = rhs.download + rhs.upload
            if lTotal != rTotal { return lTotal > rTotal }

            let lStart = startEpochs[lhs.id] ?? 0
            let rStart = startEpochs[rhs.id] ?? 0
            if lStart != rStart { return lStart > rStart }

            return lhs.id < rhs.id
        }
    }
}

struct ConnectionsSnapshot: Codable, Equatable {
    let downloadTotal: Int64
    let uploadTotal: Int64
    let memory: Int64
    let connections: [ProxyConnection]

    enum CodingKeys: String, CodingKey {
        case downloadTotal, uploadTotal, memory, connections
    }

    init(downloadTotal: Int64, uploadTotal: Int64, memory: Int64, connections: [ProxyConnection]) {
        self.downloadTotal = downloadTotal
        self.uploadTotal = uploadTotal
        self.memory = memory
        self.connections = connections
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        downloadTotal = try c.decodeIfPresent(Int64.self, forKey: .downloadTotal) ?? 0
        uploadTotal = try c.decodeIfPresent(Int64.self, forKey: .uploadTotal) ?? 0
        memory = try c.decodeIfPresent(Int64.self, forKey: .memory) ?? 0
        connections = try c.decodeIfPresent([ProxyConnection].self, forKey: .connections) ?? []
    }
}

struct LogEntry: Codable, Identifiable, Equatable {
    var id: String { seq.map(String.init) ?? "\(timestamp.timeIntervalSince1970)-\(source)-\(message)" }
    let seq: UInt64?
    let timestamp: Date
    let source: String
    let level: String
    let message: String

    enum CodingKeys: String, CodingKey {
        case seq, timestamp, source, level, message
    }

    init(seq: UInt64? = nil, timestamp: Date, source: String, level: String, message: String) {
        self.seq = seq
        self.timestamp = timestamp
        self.source = source
        self.level = level
        self.message = message
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        seq = try c.decodeIfPresent(UInt64.self, forKey: .seq)
        timestamp = try c.decode(Date.self, forKey: .timestamp)
        source = try c.decodeIfPresent(String.self, forKey: .source) ?? ""
        level = try c.decodeIfPresent(String.self, forKey: .level) ?? "info"
        message = try c.decodeIfPresent(String.self, forKey: .message) ?? ""
    }
}

struct LogsResponse: Codable {
    let logs: [LogEntry]

    enum CodingKeys: String, CodingKey {
        case logs
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        logs = try c.decodeIfPresent([LogEntry].self, forKey: .logs) ?? []
    }
}

struct ServiceStatus: Codable, Equatable {
    let installed: Bool
    let loaded: Bool
    let privileged: Bool
    let runningMode: String
    let label: String
    let plistPath: String
}

struct ServiceScriptsResponse: Codable {
    let plist: String
    let installScript: String
    let uninstallScript: String
}

struct APIErrorResponse: Codable {
    let error: String
    let code: String
}

struct RulesSummary: Codable, Equatable {
    var customCount: Int
    var enabledCustomCount: Int
    var ruleSetCount: Int
    var enabledRuleSetCount: Int

    init(customCount: Int = 0, enabledCustomCount: Int = 0, ruleSetCount: Int = 0, enabledRuleSetCount: Int = 0) {
        self.customCount = customCount
        self.enabledCustomCount = enabledCustomCount
        self.ruleSetCount = ruleSetCount
        self.enabledRuleSetCount = enabledRuleSetCount
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        customCount = try c.decodeIfPresent(Int.self, forKey: .customCount) ?? 0
        enabledCustomCount = try c.decodeIfPresent(Int.self, forKey: .enabledCustomCount) ?? 0
        ruleSetCount = try c.decodeIfPresent(Int.self, forKey: .ruleSetCount) ?? 0
        enabledRuleSetCount = try c.decodeIfPresent(Int.self, forKey: .enabledRuleSetCount) ?? 0
    }

    static let empty = RulesSummary()
}

struct CustomRuleItem: Codable, Equatable, Identifiable {
    var id: String
    var enabled: Bool
    var content: String
    var placement: String
    var note: String
    var type: String
    var payload: String
    var policy: String
    var noResolve: Bool

    enum CodingKeys: String, CodingKey {
        case id, enabled, content, placement, note, type, payload, policy, noResolve
    }

    init(
        id: String,
        enabled: Bool = true,
        content: String,
        placement: String = "before",
        note: String = "",
        type: String = "",
        payload: String = "",
        policy: String = "",
        noResolve: Bool = false
    ) {
        self.id = id
        self.enabled = enabled
        self.content = content
        self.placement = placement
        self.note = note
        self.type = type
        self.payload = payload
        self.policy = policy
        self.noResolve = noResolve
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? true
        content = try c.decodeIfPresent(String.self, forKey: .content) ?? ""
        placement = try c.decodeIfPresent(String.self, forKey: .placement) ?? "before"
        note = try c.decodeIfPresent(String.self, forKey: .note) ?? ""
        type = try c.decodeIfPresent(String.self, forKey: .type) ?? ""
        payload = try c.decodeIfPresent(String.self, forKey: .payload) ?? ""
        policy = try c.decodeIfPresent(String.self, forKey: .policy) ?? ""
        noResolve = try c.decodeIfPresent(Bool.self, forKey: .noResolve) ?? false
    }
}

struct RuleSetItem: Codable, Equatable, Identifiable {
    var id: String
    var providerId: String
    var name: String
    var url: String
    var policy: String
    var enabled: Bool
    var interval: Int
    var behavior: String
    var format: String

    enum CodingKeys: String, CodingKey {
        case id, providerId, name, url, policy, enabled, interval, behavior, format
    }

    init(
        id: String,
        providerId: String = "",
        name: String,
        url: String,
        policy: String,
        enabled: Bool = true,
        interval: Int = 86400,
        behavior: String = "classical",
        format: String = "text"
    ) {
        self.id = id
        self.providerId = providerId
        self.name = name
        self.url = url
        self.policy = policy
        self.enabled = enabled
        self.interval = interval
        self.behavior = behavior
        self.format = format
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        providerId = try c.decodeIfPresent(String.self, forKey: .providerId) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
        policy = try c.decodeIfPresent(String.self, forKey: .policy) ?? ""
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? true
        interval = try c.decodeIfPresent(Int.self, forKey: .interval) ?? 86400
        behavior = try c.decodeIfPresent(String.self, forKey: .behavior) ?? "classical"
        format = try c.decodeIfPresent(String.self, forKey: .format) ?? "text"
    }

    var sourceHost: String {
        URL(string: url)?.host ?? url
    }
}

struct RulesWorkspace: Codable, Equatable {
    var customRules: [CustomRuleItem]
    var ruleSets: [RuleSetItem]
    var availablePolicies: [String]
    var fallbackRules: [String]
    var summary: RulesSummary

    enum CodingKeys: String, CodingKey {
        case customRules, ruleSets, availablePolicies, fallbackRules, summary
    }

    init(
        customRules: [CustomRuleItem] = [],
        ruleSets: [RuleSetItem] = [],
        availablePolicies: [String] = ["🚀 节点选择", "🎯 全球直连", "🛑 全球拦截", "DIRECT", "REJECT"],
        fallbackRules: [String] = [],
        summary: RulesSummary = .empty
    ) {
        self.customRules = customRules
        self.ruleSets = ruleSets
        self.availablePolicies = availablePolicies
        self.fallbackRules = fallbackRules
        self.summary = summary
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        customRules = try c.decodeIfPresent([CustomRuleItem].self, forKey: .customRules) ?? []
        ruleSets = try c.decodeIfPresent([RuleSetItem].self, forKey: .ruleSets) ?? []
        availablePolicies = try c.decodeIfPresent([String].self, forKey: .availablePolicies) ?? []
        fallbackRules = try c.decodeIfPresent([String].self, forKey: .fallbackRules) ?? []
        summary = try c.decodeIfPresent(RulesSummary.self, forKey: .summary) ?? .empty
    }

    static let empty = RulesWorkspace()
}

struct SmartNodeSnapshot: Codable, Identifiable, Equatable {
    var name: String
    var score: Double
    var ttfbMs: Double
    var dialMs: Double
    var urlTestMs: Int
    var successRate: Double
    var samples: Int64
    var activeConns: Int
    var circuitOpen: Bool
    var cooldownSec: Int
    var reason: String
    var pinned: Bool

    var id: String { name }

    enum CodingKeys: String, CodingKey {
        case name, score, ttfbMs, dialMs, urlTestMs, successRate
        case samples, activeConns, circuitOpen, cooldownSec, reason, pinned
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        score = try c.decodeIfPresent(Double.self, forKey: .score) ?? 0
        ttfbMs = try c.decodeIfPresent(Double.self, forKey: .ttfbMs) ?? 0
        dialMs = try c.decodeIfPresent(Double.self, forKey: .dialMs) ?? 0
        urlTestMs = try c.decodeIfPresent(Int.self, forKey: .urlTestMs) ?? 0
        successRate = try c.decodeIfPresent(Double.self, forKey: .successRate) ?? 100
        samples = try c.decodeIfPresent(Int64.self, forKey: .samples) ?? 0
        activeConns = try c.decodeIfPresent(Int.self, forKey: .activeConns) ?? 0
        circuitOpen = try c.decodeIfPresent(Bool.self, forKey: .circuitOpen) ?? false
        cooldownSec = try c.decodeIfPresent(Int.self, forKey: .cooldownSec) ?? 0
        reason = try c.decodeIfPresent(String.self, forKey: .reason) ?? ""
        pinned = try c.decodeIfPresent(Bool.self, forKey: .pinned) ?? false
    }
}

struct SmartSiteSnapshot: Codable, Identifiable, Equatable {
    var site: String
    var preferredNode: String
    var ttfbMs: Double
    var successRate: Double
    var samples: Int64
    var lastUsedAt: Date?

    var id: String { site }

    enum CodingKeys: String, CodingKey {
        case site, preferredNode, ttfbMs, successRate, samples, lastUsedAt
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        site = try c.decodeIfPresent(String.self, forKey: .site) ?? ""
        preferredNode = try c.decodeIfPresent(String.self, forKey: .preferredNode) ?? ""
        ttfbMs = try c.decodeIfPresent(Double.self, forKey: .ttfbMs) ?? 0
        successRate = try c.decodeIfPresent(Double.self, forKey: .successRate) ?? 100
        samples = try c.decodeIfPresent(Int64.self, forKey: .samples) ?? 0
        lastUsedAt = try c.decodeIfPresent(Date.self, forKey: .lastUsedAt)
    }
}

struct SmartGroupSnapshot: Codable, Identifiable, Equatable {
    var name: String
    var activeBest: String
    var pinned: String
    var memberCount: Int
    var decisions: Int64
    var failovers: Int64
    var siteCount: Int
    var nodes: [SmartNodeSnapshot]
    var sites: [SmartSiteSnapshot]

    var id: String { name }

    enum CodingKeys: String, CodingKey {
        case name, activeBest, pinned, memberCount, decisions, failovers, siteCount, nodes, sites
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        activeBest = try c.decodeIfPresent(String.self, forKey: .activeBest) ?? ""
        pinned = try c.decodeIfPresent(String.self, forKey: .pinned) ?? ""
        memberCount = try c.decodeIfPresent(Int.self, forKey: .memberCount) ?? 0
        decisions = try c.decodeIfPresent(Int64.self, forKey: .decisions) ?? 0
        failovers = try c.decodeIfPresent(Int64.self, forKey: .failovers) ?? 0
        siteCount = try c.decodeIfPresent(Int.self, forKey: .siteCount) ?? 0
        nodes = try c.decodeIfPresent([SmartNodeSnapshot].self, forKey: .nodes) ?? []
        sites = try c.decodeIfPresent([SmartSiteSnapshot].self, forKey: .sites) ?? []
    }
}

struct SmartStatus: Codable, Equatable {
    var algorithm: String
    var totalDecisions: Int64
    var totalFailovers: Int64
    var trackedSites: Int
    var telemetryCount: Int
    var persistedAt: Date?
    var groups: [SmartGroupSnapshot]

    enum CodingKeys: String, CodingKey {
        case algorithm, totalDecisions, totalFailovers, trackedSites, telemetryCount, persistedAt, groups
    }

    init(
        algorithm: String = "contextual-bandit-v1",
        totalDecisions: Int64 = 0,
        totalFailovers: Int64 = 0,
        trackedSites: Int = 0,
        telemetryCount: Int = 0,
        persistedAt: Date? = nil,
        groups: [SmartGroupSnapshot] = []
    ) {
        self.algorithm = algorithm
        self.totalDecisions = totalDecisions
        self.totalFailovers = totalFailovers
        self.trackedSites = trackedSites
        self.telemetryCount = telemetryCount
        self.persistedAt = persistedAt
        self.groups = groups
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        algorithm = try c.decodeIfPresent(String.self, forKey: .algorithm) ?? "contextual-bandit-v1"
        totalDecisions = try c.decodeIfPresent(Int64.self, forKey: .totalDecisions) ?? 0
        totalFailovers = try c.decodeIfPresent(Int64.self, forKey: .totalFailovers) ?? 0
        trackedSites = try c.decodeIfPresent(Int.self, forKey: .trackedSites) ?? 0
        telemetryCount = try c.decodeIfPresent(Int.self, forKey: .telemetryCount) ?? 0
        persistedAt = try c.decodeIfPresent(Date.self, forKey: .persistedAt)
        groups = try c.decodeIfPresent([SmartGroupSnapshot].self, forKey: .groups) ?? []
    }

    static let empty = SmartStatus()
}

struct GatewayDevice: Codable, Identifiable, Equatable {
    var id: String
    var mac: String
    var ip: String
    var name: String
    var alias: String
    var hostname: String
    var vendor: String
    var icon: String
    var policy: String
    var effectivePolicy: String
    var note: String
    var saved: Bool
    var online: Bool
    var activeConnections: Int
    var uploadBytes: Int64
    var downloadBytes: Int64
    var uploadRate: Int64
    var downloadRate: Int64
    var topHosts: [String]
    var activeChains: [String]
    var firstSeen: Date?
    var lastSeen: Date?

    enum CodingKeys: String, CodingKey {
        case id, mac, ip, name, alias, hostname, vendor, icon, policy, effectivePolicy, note
        case saved, online, activeConnections, uploadBytes, downloadBytes, uploadRate, downloadRate
        case topHosts, activeChains, firstSeen, lastSeen
    }

    init(
        id: String,
        mac: String = "",
        ip: String,
        name: String = "",
        alias: String = "",
        hostname: String = "",
        vendor: String = "",
        icon: String = "generic",
        policy: String = "",
        effectivePolicy: String = "跟随规则",
        note: String = "",
        saved: Bool = false,
        online: Bool = false,
        activeConnections: Int = 0,
        uploadBytes: Int64 = 0,
        downloadBytes: Int64 = 0,
        uploadRate: Int64 = 0,
        downloadRate: Int64 = 0,
        topHosts: [String] = [],
        activeChains: [String] = [],
        firstSeen: Date? = nil,
        lastSeen: Date? = nil
    ) {
        self.id = id
        self.mac = mac
        self.ip = ip
        self.name = name
        self.alias = alias
        self.hostname = hostname
        self.vendor = vendor
        self.icon = icon
        self.policy = policy
        self.effectivePolicy = effectivePolicy
        self.note = note
        self.saved = saved
        self.online = online
        self.activeConnections = activeConnections
        self.uploadBytes = uploadBytes
        self.downloadBytes = downloadBytes
        self.uploadRate = uploadRate
        self.downloadRate = downloadRate
        self.topHosts = topHosts
        self.activeChains = activeChains
        self.firstSeen = firstSeen
        self.lastSeen = lastSeen
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        mac = try c.decodeIfPresent(String.self, forKey: .mac) ?? ""
        ip = try c.decodeIfPresent(String.self, forKey: .ip) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        alias = try c.decodeIfPresent(String.self, forKey: .alias) ?? ""
        hostname = try c.decodeIfPresent(String.self, forKey: .hostname) ?? ""
        vendor = try c.decodeIfPresent(String.self, forKey: .vendor) ?? ""
        icon = try c.decodeIfPresent(String.self, forKey: .icon) ?? "generic"
        policy = try c.decodeIfPresent(String.self, forKey: .policy) ?? ""
        effectivePolicy = try c.decodeIfPresent(String.self, forKey: .effectivePolicy) ?? "跟随规则"
        note = try c.decodeIfPresent(String.self, forKey: .note) ?? ""
        saved = try c.decodeIfPresent(Bool.self, forKey: .saved) ?? false
        online = try c.decodeIfPresent(Bool.self, forKey: .online) ?? false
        activeConnections = try c.decodeIfPresent(Int.self, forKey: .activeConnections) ?? 0
        uploadBytes = try c.decodeIfPresent(Int64.self, forKey: .uploadBytes) ?? 0
        downloadBytes = try c.decodeIfPresent(Int64.self, forKey: .downloadBytes) ?? 0
        uploadRate = try c.decodeIfPresent(Int64.self, forKey: .uploadRate) ?? 0
        downloadRate = try c.decodeIfPresent(Int64.self, forKey: .downloadRate) ?? 0
        topHosts = try c.decodeIfPresent([String].self, forKey: .topHosts) ?? []
        activeChains = try c.decodeIfPresent([String].self, forKey: .activeChains) ?? []
        firstSeen = try c.decodeIfPresent(Date.self, forKey: .firstSeen)
        lastSeen = try c.decodeIfPresent(Date.self, forKey: .lastSeen)
    }

    var sfSymbol: String {
        switch icon {
        case "desktop": return "desktopcomputer"
        case "laptop": return "laptopcomputer"
        case "phone": return "iphone"
        case "tablet": return "ipad"
        case "tv": return "appletv"
        case "game": return "gamecontroller"
        case "server": return "server.rack"
        case "speaker": return "hifispeaker"
        case "iot": return "lightbulb"
        case "router": return "wifi.router"
        default: return "cpu"
        }
    }
}

struct GatewayDeviceUpsertRequest: Encodable {
    var id: String?
    var mac: String?
    var ip: String
    var name: String
    var icon: String
    var policy: String
    var note: String
    var closeConnections: Bool = true
}

struct GatewayDevicesSnapshot: Codable, Equatable {
    var gatewayMode: Bool
    var gatewayActive: Bool
    var allowLan: Bool
    var lanIp: String
    var mixedPort: Int
    var appMode: String
    var globalTarget: String
    var availablePolicies: [String]
    var devices: [GatewayDevice]
    var onlineCount: Int
    var totalCount: Int

    enum CodingKeys: String, CodingKey {
        case gatewayMode, gatewayActive, allowLan, lanIp, mixedPort, appMode, globalTarget
        case availablePolicies, devices, onlineCount, totalCount
    }

    init(
        gatewayMode: Bool = false,
        gatewayActive: Bool = false,
        allowLan: Bool = false,
        lanIp: String = "",
        mixedPort: Int = 7890,
        appMode: String = "rule",
        globalTarget: String = "",
        availablePolicies: [String] = [],
        devices: [GatewayDevice] = [],
        onlineCount: Int = 0,
        totalCount: Int = 0
    ) {
        self.gatewayMode = gatewayMode
        self.gatewayActive = gatewayActive
        self.allowLan = allowLan
        self.lanIp = lanIp
        self.mixedPort = mixedPort
        self.appMode = appMode
        self.globalTarget = globalTarget
        self.availablePolicies = availablePolicies
        self.devices = devices
        self.onlineCount = onlineCount
        self.totalCount = totalCount
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        gatewayMode = try c.decodeIfPresent(Bool.self, forKey: .gatewayMode) ?? false
        gatewayActive = try c.decodeIfPresent(Bool.self, forKey: .gatewayActive) ?? false
        allowLan = try c.decodeIfPresent(Bool.self, forKey: .allowLan) ?? false
        lanIp = try c.decodeIfPresent(String.self, forKey: .lanIp) ?? ""
        mixedPort = try c.decodeIfPresent(Int.self, forKey: .mixedPort) ?? 7890
        appMode = try c.decodeIfPresent(String.self, forKey: .appMode) ?? "rule"
        globalTarget = try c.decodeIfPresent(String.self, forKey: .globalTarget) ?? ""
        availablePolicies = try c.decodeIfPresent([String].self, forKey: .availablePolicies) ?? []
        devices = try c.decodeIfPresent([GatewayDevice].self, forKey: .devices) ?? []
        onlineCount = try c.decodeIfPresent(Int.self, forKey: .onlineCount) ?? 0
        totalCount = try c.decodeIfPresent(Int.self, forKey: .totalCount) ?? 0
    }

    static let empty = GatewayDevicesSnapshot()
}

enum SidebarTab: String, CaseIterable, Identifiable {
    case overview = "Overview"
    case proxies = "Proxies"
    case profiles = "Profiles"
    case rules = "Rules"
    case mesh = "Mesh"
    case gateway = "Gateway"
    case connections = "Connections"
    case logs = "Logs"
    case settings = "Settings"

    var id: String { rawValue }

    var title: String {
        switch self {
        case .overview: return "概览"
        case .proxies: return "节点"
        case .profiles: return "订阅"
        case .rules: return "规则"
        case .mesh: return "组网"
        case .gateway: return "网关"
        case .connections: return "连接"
        case .logs: return "日志"
        case .settings: return "设置"
        }
    }

    var systemImage: String {
        switch self {
        case .overview: return "square.grid.2x2"
        case .proxies: return "point.3.connected.trianglepath.dotted"
        case .profiles: return "tray.full"
        case .rules: return "list.bullet.rectangle"
        case .mesh: return "network.badge.shield.half.filled"
        case .gateway: return "wifi.router"
        case .connections: return "arrow.left.arrow.right.circle"
        case .logs: return "doc.text.magnifyingglass"
        case .settings: return "gearshape"
        }
    }
}

enum ByteFormat {
    static func rate(_ bytesPerSec: Int64) -> String {
        "\(bytes(bytesPerSec))/s"
    }

    static func bytes(_ count: Int64) -> String {
        let val = Double(max(0, count))
        let units = ["B", "KB", "MB", "GB", "TB"]
        var size = val
        var idx = 0
        while size >= 1024 && idx < units.count - 1 {
            size /= 1024
            idx += 1
        }
        if idx == 0 {
            return "\(Int64(size)) B"
        }
        return String(format: "%.1f %@", size, units[idx])
    }
}

struct RouteTraceStep: Codable, Equatable {
    let stage: String
    let detail: String
    let result: String
}

struct RouteTraceResult: Codable, Equatable {
    let target: String
    let host: String
    let resolvedIp: String?
    let dnsMode: String
    let network: String
    let port: Int
    let sourceIp: String?
    let process: String?
    let tunnelMode: String
    let matchedRule: String
    let ruleType: String
    let rulePayload: String?
    let ruleIndex: Int
    let rulesChecked: Int
    let policy: String
    let chains: [String]
    let finalOutbound: String
    let outboundType: String?
    let supportUdp: Bool
    let steps: [RouteTraceStep]
}
