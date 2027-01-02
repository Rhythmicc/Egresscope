import Foundation

enum DaemonClientError: LocalizedError {
    case notConfigured
    case invalidURL(String)
    case httpError(statusCode: Int, code: String, message: String)
    case decodingFailed(String)
    case invalidResponse

    var errorDescription: String? {
        switch self {
        case .notConfigured:
            return "尚未连接到 Egresscope 后台守护进程"
        case .invalidURL(let raw):
            return "无效的本地接口地址: \(raw)"
        case .httpError(_, _, let message):
            return message
        case .decodingFailed(let detail):
            return "接口数据解析失败: \(detail)"
        case .invalidResponse:
            return "守护进程返回了无效的响应数据"
        }
    }

    var apiCode: String? {
        if case .httpError(_, let code, _) = self {
            return code
        }
        return nil
    }
}

private enum ISO8601DateCache {
    private static let lock = NSLock()
    private static let fractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    private static let standard: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    static func parse(_ str: String) -> Date? {
        lock.lock()
        defer { lock.unlock() }
        return fractional.date(from: str) ?? standard.date(from: str)
    }
}

final class DaemonClient {
    private let session: URLSession
    private var baseURL: URL?
    private var token: String = ""

    private let decoder: JSONDecoder = {
        let dec = JSONDecoder()
        dec.dateDecodingStrategy = .custom { decoder in
            let container = try decoder.singleValueContainer()
            let str = try container.decode(String.self)
            if let date = ISO8601DateCache.parse(str) {
                return date
            }
            throw DecodingError.dataCorruptedError(in: container, debugDescription: "Invalid ISO8601 date: \(str)")
        }
        return dec
    }()

    private let encoder: JSONEncoder = {
        let enc = JSONEncoder()
        enc.dateEncodingStrategy = .iso8601
        return enc
    }()

    init() {
        // Explicit ephemeral session with empty proxy dictionary so local IPC never loops through System Proxy.
        let cfg = URLSessionConfiguration.ephemeral
        cfg.connectionProxyDictionary = [:]
        cfg.timeoutIntervalForRequest = 15
        cfg.timeoutIntervalForResource = 120
        self.session = URLSession(configuration: cfg)
    }

    func configure(ipcAddr: String, token: String) {
        self.baseURL = URL(string: "http://\(ipcAddr)")
        self.token = token
    }

    func reset() {
        self.baseURL = nil
        self.token = ""
    }

    static func decodeRuntime(from data: Data) throws -> RuntimeInfo {
        let dec = JSONDecoder()
        dec.dateDecodingStrategy = .custom { decoder in
            let container = try decoder.singleValueContainer()
            let str = try container.decode(String.self)
            if let d = ISO8601DateCache.parse(str) { return d }
            throw DecodingError.dataCorruptedError(in: container, debugDescription: "Invalid date")
        }
        return try dec.decode(RuntimeInfo.self, from: data)
    }

    func checkHealth(ipcAddr: String) async throws -> HealthResponse {
        guard let url = URL(string: "http://\(ipcAddr)/health") else {
            throw DaemonClientError.invalidURL(ipcAddr)
        }
        var req = URLRequest(url: url)
        req.timeoutInterval = 2
        let (data, resp) = try await session.data(for: req)
        guard let http = resp as? HTTPURLResponse, (200..<300).contains(http.statusCode) else {
            throw DaemonClientError.invalidResponse
        }
        return try decoder.decode(HealthResponse.self, from: data)
    }

    func getStatus() async throws -> DaemonStatus {
        try await request("GET", path: "/api/v1/status")
    }

    func startCore() async throws -> DaemonStatus {
        try await request("POST", path: "/api/v1/core/start")
    }

    func stopCore() async throws -> DaemonStatus {
        try await request("POST", path: "/api/v1/core/stop")
    }

    func restartCore() async throws -> DaemonStatus {
        try await request("POST", path: "/api/v1/core/restart")
    }

    func shutdownDaemon() async throws {
        struct EmptyResp: Codable { let ok: Bool }
        let _: EmptyResp = try await request("POST", path: "/api/v1/daemon/shutdown")
    }

    func getProfiles() async throws -> ProfilesResponse {
        try await request("GET", path: "/api/v1/profiles")
    }

    func addProfile(name: String, url: String, kind: String = "subscription", activate: Bool = true) async throws -> Profile {
        struct AddBody: Encodable {
            let name: String
            let url: String
            let kind: String
            let activate: Bool
        }
        return try await request("POST", path: "/api/v1/profiles", body: AddBody(name: name, url: url, kind: kind, activate: activate))
    }

    func addLocalYAMLProfile(name: String, yaml: String, kind: String = "local_yaml", activate: Bool = true) async throws -> Profile {
        struct AddYAMLBody: Encodable {
            let name: String
            let yaml: String
            let kind: String
            let activate: Bool
        }
        return try await request("POST", path: "/api/v1/profiles", body: AddYAMLBody(name: name, yaml: yaml, kind: kind, activate: activate))
    }

    func editProfile(
        id: String,
        name: String,
        url: String? = nil,
        yaml: String? = nil
    ) async throws -> Profile {
        struct EditBody: Encodable {
            let name: String
            let url: String?
            let yaml: String?
        }
        let cleanedName = name.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanedURL = url?.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanedYAML = yaml?.trimmingCharacters(in: .whitespacesAndNewlines)
        let body = EditBody(
            name: cleanedName,
            url: (cleanedURL?.isEmpty == false) ? cleanedURL : nil,
            yaml: (cleanedYAML?.isEmpty == false) ? yaml : nil
        )
        return try await request("PUT", path: "/api/v1/profiles/\(escapePath(id))", body: body)
    }

    func updateProfile(id: String) async throws -> Profile {
        try await request("POST", path: "/api/v1/profiles/\(escapePath(id))/update")
    }

    func activateProfile(id: String) async throws -> DaemonStatus {
        try await request("POST", path: "/api/v1/profiles/\(escapePath(id))/activate")
    }

    func toggleProfile(id: String, enabled: Bool) async throws -> DaemonStatus {
        struct Body: Encodable { let enabled: Bool }
        return try await request("POST", path: "/api/v1/profiles/\(escapePath(id))/toggle", body: Body(enabled: enabled))
    }

    func setActiveProfiles(ids: [String]) async throws -> DaemonStatus {
        struct Body: Encodable { let profileIds: [String] }
        return try await request("PUT", path: "/api/v1/profiles/active", body: Body(profileIds: ids))
    }

    func deleteProfile(id: String) async throws -> ProfilesResponse {
        try await request("DELETE", path: "/api/v1/profiles/\(escapePath(id))")
    }

    func updateSettings(_ settings: Settings) async throws -> DaemonStatus {
        try await request("PUT", path: "/api/v1/settings", body: settings)
    }

    func updateTailscale(_ payload: TailscaleUpdateRequest) async throws -> DaemonStatus {
        let data = try encoder.encode(payload)
        return try await send("PUT", path: "/api/v1/tailscale", bodyData: data, timeoutInterval: 30)
    }

    func logoutTailscale() async throws -> DaemonStatus {
        try await send("POST", path: "/api/v1/tailscale/logout", bodyData: nil, timeoutInterval: 30)
    }

    func connectTailscale() async throws -> DaemonStatus {
        try await send("POST", path: "/api/v1/tailscale/connect", bodyData: nil, timeoutInterval: 15)
    }

    func requestTailscaleLogin() async throws -> DaemonStatus {
        try await send("POST", path: "/api/v1/tailscale/login", bodyData: nil, timeoutInterval: 25)
    }

    func setTailscaleExitNode(_ exitNode: String) async throws -> DaemonStatus {
        struct Body: Encodable { let exitNode: String }
        let data = try encoder.encode(Body(exitNode: exitNode))
        return try await send("POST", path: "/api/v1/tailscale/exit-node", bodyData: data, timeoutInterval: 20)
    }

    func pingTailscalePeer(_ addr: String) async throws -> TailscalePingResult {
        struct Body: Encodable { let addr: String }
        let data = try encoder.encode(Body(addr: addr))
        return try await send("POST", path: "/api/v1/tailscale/ping", bodyData: data, timeoutInterval: 10)
    }

    // MARK: - Rules

    func getRules() async throws -> RulesWorkspace {
        try await request("GET", path: "/api/v1/rules")
    }

    func addCustomRule(content: String, placement: String, note: String, enabled: Bool = true) async throws -> RulesWorkspace {
        struct Body: Encodable {
            let content: String
            let placement: String
            let note: String
            let enabled: Bool
        }
        let data = try encoder.encode(Body(content: content, placement: placement, note: note, enabled: enabled))
        return try await send("POST", path: "/api/v1/rules/custom", bodyData: data, timeoutInterval: 20)
    }

    func updateCustomRule(id: String, content: String? = nil, placement: String? = nil, note: String? = nil, enabled: Bool? = nil) async throws -> RulesWorkspace {
        struct Body: Encodable {
            let content: String?
            let placement: String?
            let note: String?
            let enabled: Bool?
        }
        let data = try encoder.encode(Body(content: content, placement: placement, note: note, enabled: enabled))
        return try await send("PUT", path: "/api/v1/rules/custom/\(escapePath(id))", bodyData: data, timeoutInterval: 20)
    }

    func deleteCustomRule(id: String) async throws -> RulesWorkspace {
        try await send("DELETE", path: "/api/v1/rules/custom/\(escapePath(id))", bodyData: nil, timeoutInterval: 20)
    }

    func moveCustomRule(id: String, direction: String) async throws -> RulesWorkspace {
        struct Body: Encodable { let direction: String }
        let data = try encoder.encode(Body(direction: direction))
        return try await send("POST", path: "/api/v1/rules/custom/\(escapePath(id))/move", bodyData: data, timeoutInterval: 20)
    }

    func addRuleSet(name: String, url: String, policy: String, interval: Int, behavior: String, format: String, enabled: Bool = true) async throws -> RulesWorkspace {
        struct Body: Encodable {
            let name: String
            let url: String
            let policy: String
            let interval: Int
            let behavior: String
            let format: String
            let enabled: Bool
        }
        let data = try encoder.encode(Body(name: name, url: url, policy: policy, interval: interval, behavior: behavior, format: format, enabled: enabled))
        return try await send("POST", path: "/api/v1/rules/sets", bodyData: data, timeoutInterval: 25)
    }

    func updateRuleSet(
        id: String,
        name: String? = nil,
        url: String? = nil,
        policy: String? = nil,
        interval: Int? = nil,
        behavior: String? = nil,
        format: String? = nil,
        enabled: Bool? = nil
    ) async throws -> RulesWorkspace {
        struct Body: Encodable {
            let name: String?
            let url: String?
            let policy: String?
            let interval: Int?
            let behavior: String?
            let format: String?
            let enabled: Bool?
        }
        let data = try encoder.encode(Body(name: name, url: url, policy: policy, interval: interval, behavior: behavior, format: format, enabled: enabled))
        return try await send("PUT", path: "/api/v1/rules/sets/\(escapePath(id))", bodyData: data, timeoutInterval: 25)
    }

    func deleteRuleSet(id: String) async throws -> RulesWorkspace {
        try await send("DELETE", path: "/api/v1/rules/sets/\(escapePath(id))", bodyData: nil, timeoutInterval: 25)
    }

    func moveRuleSet(id: String, direction: String) async throws -> RulesWorkspace {
        struct Body: Encodable { let direction: String }
        let data = try encoder.encode(Body(direction: direction))
        return try await send("POST", path: "/api/v1/rules/sets/\(escapePath(id))/move", bodyData: data, timeoutInterval: 25)
    }

    func refreshRuleSets(id: String? = nil) async throws -> Int {
        struct Body: Encodable { let id: String }
        struct Resp: Codable { let ok: Bool; let refreshed: Int }
        let data = id.flatMap { try? encoder.encode(Body(id: $0)) }
        let resp: Resp = try await send("POST", path: "/api/v1/rules/sets/refresh", bodyData: data, timeoutInterval: 65)
        return resp.refreshed
    }

    func resetRuleSets() async throws -> RulesWorkspace {
        try await send("POST", path: "/api/v1/rules/sets/reset", bodyData: nil, timeoutInterval: 25)
    }

    func refreshEgress() async throws -> EgressInfo {
        try await send("POST", path: "/api/v1/diagnostics/egress/refresh", bodyData: nil, timeoutInterval: 20)
    }

    func checkServices() async throws -> ServiceProbesSnapshot {
        try await send("POST", path: "/api/v1/diagnostics/services/check", bodyData: nil, timeoutInterval: 20)
    }

    func traceRoute(target: String, network: String = "tcp", port: Int = 443, sourceIP: String = "", process: String = "") async throws -> RouteTraceResult {
        struct TraceReq: Encodable {
            let target: String
            let network: String
            let port: Int
            let sourceIp: String?
            let process: String?
        }
        let body = TraceReq(
            target: target,
            network: network,
            port: port,
            sourceIp: sourceIP.isEmpty ? nil : sourceIP,
            process: process.isEmpty ? nil : process
        )
        let data = try encoder.encode(body)
        return try await send("POST", path: "/api/v1/diagnostics/trace", bodyData: data, timeoutInterval: 10)
    }

    func getGeoIP() async throws -> GeoIPStatus {
        try await request("GET", path: "/api/v1/geoip")
    }

    func updateGeoIP() async throws -> GeoIPStatus {
        try await send("POST", path: "/api/v1/geoip/update", bodyData: nil, timeoutInterval: 120)
    }

    func importGeoIP(data: Data) async throws -> GeoIPStatus {
        try await send(
            "POST",
            path: "/api/v1/geoip/import",
            bodyData: data,
            contentType: "application/octet-stream",
            timeoutInterval: 60
        )
    }

    func getProxies() async throws -> [String: ProxyNode] {
        let resp: ProxiesResponse = try await request("GET", path: "/api/v1/proxies")
        return resp.proxies
    }

    func selectProxy(group: String, target: String) async throws {
        struct Body: Encodable { let name: String }
        struct OkResp: Codable { let ok: Bool }
        let _: OkResp = try await request("PUT", path: "/api/v1/proxies/\(escapePath(group))", body: Body(name: target))
    }

    func testProxyDelay(name: String, testURL: String = "https://www.gstatic.com/generate_204", timeoutMs: Int = 5000) async throws -> Int {
        struct DelayResp: Codable { let delay: Int }
        let query = "url=\(escapeQuery(testURL))&timeout=\(timeoutMs)"
        let resp: DelayResp = try await request("GET", path: "/api/v1/proxies/\(escapePath(name))/delay?\(query)")
        return resp.delay
    }

    func testGroupDelay(group: String, testURL: String = "https://www.gstatic.com/generate_204", timeoutMs: Int = 5000) async throws -> [String: Int] {
        let query = "url=\(escapeQuery(testURL))&timeout=\(timeoutMs)"
        return try await request("GET", path: "/api/v1/group/\(escapePath(group))/delay?\(query)")
    }

    func getConnections() async throws -> ConnectionsSnapshot {
        try await request("GET", path: "/api/v1/connections")
    }

    func closeAllConnections() async throws {
        struct OkResp: Codable { let ok: Bool }
        let _: OkResp = try await request("DELETE", path: "/api/v1/connections")
    }

    func closeConnection(id: String) async throws {
        struct OkResp: Codable { let ok: Bool }
        let _: OkResp = try await request("DELETE", path: "/api/v1/connections/\(escapePath(id))")
    }

    func getLogs() async throws -> [LogEntry] {
        let resp: LogsResponse = try await request("GET", path: "/api/v1/logs")
        return resp.logs
    }

    func getServiceScripts(appDaemonBin: String, appCoreDir: String, appPubKeyPath: String? = nil, dataDir: String, ownerUID: Int, ownerGID: Int, ipcPort: Int = 19098) async throws -> ServiceScriptsResponse {
        struct Body: Encodable {
            let appDaemonBin: String
            let appCoreDir: String
            let appPubKeyPath: String?
            let dataDir: String
            let ownerUid: Int
            let ownerGid: Int
            let ipcPort: Int
        }
        return try await request(
            "POST",
            path: "/api/v1/service/scripts",
            body: Body(
                appDaemonBin: appDaemonBin,
                appCoreDir: appCoreDir,
                appPubKeyPath: appPubKeyPath,
                dataDir: dataDir,
                ownerUid: ownerUID,
                ownerGid: ownerGID,
                ipcPort: ipcPort
            )
        )
    }

    func selfUpgradeService(
        appDaemonBin: String,
        appSigPath: String,
        appCoreDir: String,
        allowRollback: Bool = false
    ) async throws -> Int {
        struct Body: Encodable {
            let appDaemonBin: String
            let appSigPath: String
            let appCoreDir: String
            let allowRollback: Bool
        }
        struct Resp: Codable {
            let ok: Bool
            let installedBuild: Int
        }
        let resp: Resp = try await request(
            "POST",
            path: "/api/v1/service/self-upgrade",
            body: Body(
                appDaemonBin: appDaemonBin,
                appSigPath: appSigPath,
                appCoreDir: appCoreDir,
                allowRollback: allowRollback
            )
        )
        return resp.installedBuild
    }

    func getSmartStatus() async throws -> SmartStatus {
        try await request("GET", path: "/api/v1/smart")
    }

    func resetSmart(group: String? = nil) async throws -> SmartStatus {
        struct ResetBody: Encodable {
            let group: String
        }
        return try await request("POST", path: "/api/v1/smart/reset", body: ResetBody(group: group ?? ""))
    }

    func getGatewayDevices(forceRefresh: Bool = false) async throws -> GatewayDevicesSnapshot {
        let path = forceRefresh ? "/api/v1/gateway/devices?refresh=1" : "/api/v1/gateway/devices"
        return try await request("GET", path: path)
    }

    func upsertGatewayDevice(_ payload: GatewayDeviceUpsertRequest) async throws -> GatewayDevicesSnapshot {
        try await request("POST", path: "/api/v1/gateway/devices", body: payload)
    }

    func updateGatewayDevice(id: String, payload: GatewayDeviceUpsertRequest) async throws -> GatewayDevicesSnapshot {
        try await request("PUT", path: "/api/v1/gateway/devices/\(escapePath(id))", body: payload)
    }

    func deleteGatewayDevice(id: String) async throws -> GatewayDevicesSnapshot {
        try await request("DELETE", path: "/api/v1/gateway/devices/\(escapePath(id))")
    }

    func disconnectGatewayDevice(id: String) async throws -> Int {
        struct DisconnectResp: Codable {
            let ok: Bool
            let closedCount: Int
        }
        let resp: DisconnectResp = try await request("POST", path: "/api/v1/gateway/devices/\(escapePath(id))/disconnect")
        return resp.closedCount
    }

    private func request<T: Decodable>(_ method: String, path: String) async throws -> T {
        try await send(method, path: path, bodyData: nil)
    }

    private func request<T: Decodable, B: Encodable>(_ method: String, path: String, body: B) async throws -> T {
        let data = try encoder.encode(body)
        return try await send(method, path: path, bodyData: data)
    }

    private func send<T: Decodable>(
        _ method: String,
        path: String,
        bodyData: Data?,
        contentType: String = "application/json",
        timeoutInterval: TimeInterval? = nil
    ) async throws -> T {
        guard let baseURL else {
            throw DaemonClientError.notConfigured
        }
        guard let url = URL(string: path, relativeTo: baseURL)?.absoluteURL else {
            throw DaemonClientError.invalidURL(path)
        }
        var req = URLRequest(url: url)
        req.httpMethod = method
        if let timeoutInterval {
            req.timeoutInterval = timeoutInterval
        }
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        if let bodyData {
            req.httpBody = bodyData
            req.setValue(contentType, forHTTPHeaderField: "Content-Type")
        }

        let (data, resp) = try await session.data(for: req)
        guard let http = resp as? HTTPURLResponse else {
            throw DaemonClientError.invalidResponse
        }
        guard (200..<300).contains(http.statusCode) else {
            if let apiErr = try? decoder.decode(APIErrorResponse.self, from: data) {
                throw DaemonClientError.httpError(statusCode: http.statusCode, code: apiErr.code, message: apiErr.error)
            }
            let text = String(data: data, encoding: .utf8) ?? "HTTP \(http.statusCode)"
            throw DaemonClientError.httpError(statusCode: http.statusCode, code: "http_\(http.statusCode)", message: text)
        }
        do {
            return try decoder.decode(T.self, from: data)
        } catch let decErr as DecodingError {
            throw DaemonClientError.decodingFailed(Self.describeDecodingError(decErr, path: path))
        }
    }

    private static func describeDecodingError(_ err: DecodingError, path: String) -> String {
        func formatPath(_ codingPath: [CodingKey]) -> String {
            let keys = codingPath.map(\.stringValue)
            return keys.isEmpty ? "<root>" : keys.joined(separator: ".")
        }
        switch err {
        case .keyNotFound(let key, let ctx):
            let p = formatPath(ctx.codingPath + [key])
            return "\(path) 缺少字段 \(p)"
        case .valueNotFound(_, let ctx):
            return "\(path) 字段 \(formatPath(ctx.codingPath)) 为 null 或空值"
        case .typeMismatch(let type, let ctx):
            return "\(path) 字段 \(formatPath(ctx.codingPath)) 类型不匹配 (\(type))"
        case .dataCorrupted(let ctx):
            return "\(path) 数据格式无效 (\(formatPath(ctx.codingPath)): \(ctx.debugDescription))"
        @unknown default:
            return "\(path) \(err.localizedDescription)"
        }
    }

    private func escapePath(_ raw: String) -> String {
        var allowed = CharacterSet.urlPathAllowed
        allowed.remove(charactersIn: "/")
        return raw.addingPercentEncoding(withAllowedCharacters: allowed) ?? raw
    }

    private func escapeQuery(_ raw: String) -> String {
        raw.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? raw
    }
}
