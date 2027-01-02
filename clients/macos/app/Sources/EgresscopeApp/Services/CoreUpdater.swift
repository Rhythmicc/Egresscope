import CFNetwork
import CryptoKit
import Darwin
import Foundation

enum CoreUpdateChannel: String, CaseIterable, Codable, Sendable {
    case stable
    case alpha

    static let defaultsKey = "egresscope.coreUpdateChannel"

    static var saved: CoreUpdateChannel {
        let raw = UserDefaults.standard.string(forKey: defaultsKey) ?? CoreUpdateChannel.stable.rawValue
        return CoreUpdateChannel(rawValue: raw) ?? .stable
    }

    var title: String {
        switch self {
        case .stable: return "Stable (正式版)"
        case .alpha: return "Alpha (尝鲜版)"
        }
    }

    var shortTitle: String {
        switch self {
        case .stable: return "Stable"
        case .alpha: return "Alpha"
        }
    }

    var releaseTag: String {
        switch self {
        case .stable: return "core-channel-stable"
        case .alpha: return "core-channel-alpha"
        }
    }

    var manifestCDNURL: URL {
        URL(string: "https://github.com/Rhythmicc/Egresscope/releases/download/\(releaseTag)/core-manifest.json")!
    }

    var releaseAPIURL: URL {
        URL(string: "https://api.github.com/repos/Rhythmicc/Egresscope/releases/tags/\(releaseTag)")!
    }

    var releasePageURL: URL {
        URL(string: "https://github.com/Rhythmicc/Egresscope/releases/tag/\(releaseTag)")!
    }
}

struct CoreBundledBaseline: Equatable, Sendable {
    let mihomoVersion: String
    let daemonVersion: String
    let buildNumber: Int

    private struct CoreInfoFile: Decodable {
        let mihomoVersion: String?
        let daemonVersion: String?
        let buildNumber: Int?
    }

    static func loadFromBundle(_ bundle: Bundle = .main) -> CoreBundledBaseline {
        var mihomoVer = "v1.19.34"
        var daemonVer = ""
        var buildNo = 0

        if let infoURL = bundle.resourceURL?.appendingPathComponent("core-info.json"),
           let data = try? Data(contentsOf: infoURL),
           let decoded = try? JSONDecoder().decode(CoreInfoFile.self, from: data) {
            if let v = decoded.mihomoVersion?.trimmingCharacters(in: .whitespacesAndNewlines), !v.isEmpty {
                mihomoVer = v
            }
            if let dv = decoded.daemonVersion?.trimmingCharacters(in: .whitespacesAndNewlines), !dv.isEmpty {
                daemonVer = dv
            }
            if let b = decoded.buildNumber, b > 0 {
                buildNo = b
            }
        }

        if let sigURL = bundle.resourceURL?.appendingPathComponent("egresscoped.sig"),
           let sigText = try? String(contentsOf: sigURL, encoding: .utf8),
           let parsed = try? CoreUpdater.parseSignature(sigText) {
            buildNo = parsed.buildNumber
        }

        if buildNo <= 0 {
            let rawBuild = (bundle.object(forInfoDictionaryKey: "CFBundleVersion") as? String)?
                .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            if let b = Int(rawBuild), b > 0 {
                buildNo = b
            }
        }
        if daemonVer.isEmpty {
            let shortVer = (bundle.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String)?
                .trimmingCharacters(in: .whitespacesAndNewlines) ?? AppUpdater.currentVersion
            daemonVer = buildNo > 0 ? "\(shortVer)-\(buildNo)" : shortVer
        }

        return CoreBundledBaseline(
            mihomoVersion: mihomoVer,
            daemonVersion: daemonVer,
            buildNumber: buildNo
        )
    }
}

struct CoreAssetEntryDTO: Codable, Equatable, Sendable {
    let name: String
    let downloadUrl: String
    let size: Int64
    let sha256: String
    let sig: String?
}

struct CoreManifestDTO: Codable, Equatable, Sendable {
    let channel: String
    let mihomoVersion: String
    let mihomoRef: String?
    let goModuleVersion: String?
    let daemonVersion: String
    let buildNumber: Int
    let publishedAt: String?
    let htmlUrl: String?
    let assets: [String: CoreAssetEntryDTO]
}

struct CoreUpdateInfo: Equatable, Sendable {
    let channel: CoreUpdateChannel
    let mihomoVersion: String
    let daemonVersion: String
    let buildNumber: Int
    let publishedAt: String
    let htmlUrl: URL
    let assetName: String
    let downloadUrl: URL
    let assetSizeBytes: Int64
    let expectedArchiveSha256: String
    let expectedBinarySig: String?
}

struct CoreUpdateState: Equatable {
    var checking: Bool = false
    var checkedOnce: Bool = false
    var upToDate: Bool = false
    var available: CoreUpdateInfo? = nil
    var upgrading: Bool = false
    var rollingBack: Bool = false
    var progress: Double? = nil
    var stageMessage: String? = nil
    var error: String? = nil
}

struct StagedCorePackage: Sendable {
    let stagingDir: URL
    let binaryURL: URL
    let sigURL: URL
    let pubURL: URL?
    let verifiedBuild: Int
}

enum CoreUpdaterError: LocalizedError, Equatable {
    case httpStatus(Int)
    case channelUnavailable(CoreUpdateChannel)
    case noMatchingArchAsset(String)
    case invalidManifestURL
    case invalidResponse
    case archiveChecksumMismatch
    case archiveExtractionFailed(String)
    case unsafeArchivePath(String)
    case missingExtractedFile(String)
    case missingTrustedPublicKey
    case invalidSignatureFormat
    case invalidEd25519Signature
    case buildMismatch(expected: Int, actual: Int)

    var errorDescription: String? {
        switch self {
        case .httpStatus(let code):
            return "内核发布源暂时不可访问（HTTP \(code)）"
        case .channelUnavailable(let ch):
            return "尚未发布 \(ch.title) 独立内核包，请稍后重试"
        case .noMatchingArchAsset(let arch):
            return "内核清单中缺少适用于 \(arch) 架构的安装包"
        case .invalidManifestURL:
            return "内核包下载地址无效"
        case .invalidResponse:
            return "内核下载响应异常，请重试"
        case .archiveChecksumMismatch:
            return "内核归档 SHA-256 校验失败，已中止安装"
        case .archiveExtractionFailed(let detail):
            return "解压内核包失败：\(detail)"
        case .unsafeArchivePath(let entry):
            return "内核归档包含非法路径：\(entry)"
        case .missingExtractedFile(let name):
            return "内核包缺少必需文件：\(name)"
        case .missingTrustedPublicKey:
            return "未找到 App 内置 Ed25519 验签公钥（egresscoped.pub），无法校验内核签名"
        case .invalidSignatureFormat:
            return "内核签名文件格式无效"
        case .invalidEd25519Signature:
            return "内核 Ed25519 数字签名校验失败，已拒绝安装"
        case .buildMismatch(let expected, let actual):
            return "内核签名构建号不一致（清单 \(expected)，签名 \(actual)）"
        }
    }
}

enum CoreUpdater {
    static let signaturePrefix = "v1"
    static let domainSeparator = "egresscope-daemon/darwin/v1"

    static var hostArchKey: String {
        AppUpdater.isAppleSiliconHost ? "arm64" : "x86_64"
    }

    /// Mirrors Go `authorize.ParseDaemonBuildNumber`.
    static func parseDaemonBuildNumber(_ daemonVersion: String) -> Int {
        let trimmed = daemonVersion.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed != "dev",
              let dashIdx = trimmed.lastIndex(of: "-") else {
            return 0
        }
        let suffixStart = trimmed.index(after: dashIdx)
        guard suffixStart < trimmed.endIndex else { return 0 }
        let suffix = trimmed[suffixStart...].trimmingCharacters(in: .whitespacesAndNewlines)
        guard let n = Int(suffix), n > 0 else { return 0 }
        return n
    }

    static func parseSignature(_ sigText: String) throws -> (buildNumber: Int, signature: Data) {
        let trimmed = sigText.trimmingCharacters(in: .whitespacesAndNewlines)
        let parts = trimmed.split(separator: ":", omittingEmptySubsequences: false)
        guard parts.count == 3, parts[0] == Substring(signaturePrefix),
              let buildNo = Int(parts[1]), buildNo > 0,
              let sigData = decodeHex(String(parts[2])), sigData.count == 64 else {
            throw CoreUpdaterError.invalidSignatureFormat
        }
        return (buildNo, sigData)
    }

    static func parseTrustedPublicKeys(_ raw: String) throws -> [Curve25519.Signing.PublicKey] {
        var keys: [Curve25519.Signing.PublicKey] = []
        for line in raw.components(separatedBy: .newlines) {
            let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmed.isEmpty || trimmed.hasPrefix("#") { continue }
            guard let bytes = decodeHex(trimmed), bytes.count == 32,
                  let key = try? Curve25519.Signing.PublicKey(rawRepresentation: bytes) else {
                throw CoreUpdaterError.invalidSignatureFormat
            }
            keys.append(key)
        }
        guard !keys.isEmpty else {
            throw CoreUpdaterError.missingTrustedPublicKey
        }
        return keys
    }

    static func signingMessage(buildNumber: Int, sha256Hex: String) -> Data {
        Data("\(domainSeparator)\n\(buildNumber)\n\(sha256Hex.lowercased())\n".utf8)
    }

    static func verifyEd25519Signature(
        binaryURL: URL,
        sigText: String,
        trustedKeysText: String
    ) throws -> Int {
        let keys = try parseTrustedPublicKeys(trustedKeysText)
        let (buildNumber, sigData) = try parseSignature(sigText)
        let digestHex = try AppUpdater.sha256Hex(ofFileAt: binaryURL)
        let message = signingMessage(buildNumber: buildNumber, sha256Hex: digestHex)
        for key in keys {
            if key.isValidSignature(sigData, for: message) {
                return buildNumber
            }
        }
        throw CoreUpdaterError.invalidEd25519Signature
    }

    static func loadBundledTrustedKeysText(_ bundle: Bundle = .main) -> String? {
        guard let pubURL = bundle.resourceURL?.appendingPathComponent("egresscoped.pub"),
              let raw = try? String(contentsOf: pubURL, encoding: .utf8),
              !raw.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            return nil
        }
        return raw
    }

    static func isAlphaCoreVersion(_ version: String) -> Bool {
        let lower = version.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return lower.hasPrefix("alpha") || lower.contains("-alpha")
    }

    static func shouldOfferCoreUpdate(
        manifest: CoreManifestDTO,
        channel: CoreUpdateChannel,
        liveCoreVersion: String,
        liveDaemonBuild: Int
    ) -> Bool {
        let remoteVer = manifest.mihomoVersion.trimmingCharacters(in: .whitespacesAndNewlines)
        let liveVer = liveCoreVersion.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !remoteVer.isEmpty else { return false }
        if liveVer.isEmpty || liveVer == "embedded" || liveVer == "unknown version" {
            return true
        }

        switch channel {
        case .stable:
            if isAlphaCoreVersion(liveVer) {
                return true
            }
            if AppUpdater.isNewerVersion(remote: remoteVer, current: liveVer) {
                return true
            }
            return false
        case .alpha:
            return remoteVer.lowercased() != liveVer.lowercased()
        }
    }

    private static func makeSessionConfiguration(proxyPort: Int?, timeout: TimeInterval) -> URLSessionConfiguration {
        let config = URLSessionConfiguration.ephemeral
        config.timeoutIntervalForRequest = timeout
        config.timeoutIntervalForResource = max(timeout, 300)
        config.waitsForConnectivity = false
        if let port = proxyPort, (1...65535).contains(port) {
            config.connectionProxyDictionary = [
                kCFNetworkProxiesHTTPEnable as String: true,
                kCFNetworkProxiesHTTPProxy as String: "127.0.0.1",
                kCFNetworkProxiesHTTPPort as String: port,
                kCFNetworkProxiesHTTPSEnable as String: true,
                kCFNetworkProxiesHTTPSProxy as String: "127.0.0.1",
                kCFNetworkProxiesHTTPSPort as String: port,
            ]
        }
        return config
    }

    private static func fetchDataWithProxyFallback(
        request: URLRequest,
        proxyPort: Int?,
        timeout: TimeInterval
    ) async throws -> (Data, HTTPURLResponse) {
        func perform(port: Int?) async throws -> (Data, HTTPURLResponse) {
            let session = URLSession(configuration: makeSessionConfiguration(proxyPort: port, timeout: timeout))
            defer { session.finishTasksAndInvalidate() }
            let (data, response) = try await session.data(for: request)
            guard let http = response as? HTTPURLResponse else {
                throw CoreUpdaterError.invalidResponse
            }
            return (data, http)
        }

        if let port = proxyPort, (1...65535).contains(port) {
            if let result = try? await perform(port: port), (200..<300).contains(result.1.statusCode) {
                return result
            }
        }
        return try await perform(port: nil)
    }

    private static func fetchManifest(
        channel: CoreUpdateChannel,
        proxyPort: Int?
    ) async throws -> CoreManifestDTO {
        // 1. Primary path: GitHub Releases CDN direct asset (avoids api.github.com 60/hr IP rate limit).
        var cdnReq = URLRequest(url: channel.manifestCDNURL)
        cdnReq.timeoutInterval = 15
        cdnReq.cachePolicy = .reloadIgnoringLocalCacheData
        cdnReq.setValue("Egresscope-macOS/\(AppUpdater.currentVersion)", forHTTPHeaderField: "User-Agent")

        let (cdnData, cdnHTTP) = try await fetchDataWithProxyFallback(request: cdnReq, proxyPort: proxyPort, timeout: 15)
        if (200..<300).contains(cdnHTTP.statusCode),
           let decoded = try? JSONDecoder().decode(CoreManifestDTO.self, from: cdnData) {
            return decoded
        }

        // 2. Fallback path: GitHub Releases tag API to locate core-manifest.json download URL.
        var apiReq = URLRequest(url: channel.releaseAPIURL)
        apiReq.timeoutInterval = 15
        apiReq.setValue("application/vnd.github+json", forHTTPHeaderField: "Accept")
        apiReq.setValue("Egresscope-macOS/\(AppUpdater.currentVersion)", forHTTPHeaderField: "User-Agent")
        if let (apiData, apiHTTP) = try? await fetchDataWithProxyFallback(request: apiReq, proxyPort: proxyPort, timeout: 15),
           (200..<300).contains(apiHTTP.statusCode),
           let rel = try? JSONDecoder().decode(GitHubReleaseDTO.self, from: apiData),
           let manifestAsset = rel.assets.first(where: { $0.name == "core-manifest.json" }),
           let manifestURL = URL(string: manifestAsset.downloadUrl) {
            var directReq = URLRequest(url: manifestURL)
            directReq.timeoutInterval = 15
            directReq.setValue("Egresscope-macOS/\(AppUpdater.currentVersion)", forHTTPHeaderField: "User-Agent")
            let (mData, mHTTP) = try await fetchDataWithProxyFallback(request: directReq, proxyPort: proxyPort, timeout: 15)
            if (200..<300).contains(mHTTP.statusCode) {
                return try JSONDecoder().decode(CoreManifestDTO.self, from: mData)
            }
        }

        if cdnHTTP.statusCode == 404 {
            throw CoreUpdaterError.channelUnavailable(channel)
        }
        throw CoreUpdaterError.httpStatus(cdnHTTP.statusCode)
    }

    static func checkForCoreUpdate(
        channel: CoreUpdateChannel,
        liveCoreVersion: String,
        liveDaemonBuild: Int,
        proxyPort: Int?,
        archKey: String = CoreUpdater.hostArchKey
    ) async throws -> CoreUpdateInfo? {
        let manifest = try await fetchManifest(channel: channel, proxyPort: proxyPort)
        guard shouldOfferCoreUpdate(
            manifest: manifest,
            channel: channel,
            liveCoreVersion: liveCoreVersion,
            liveDaemonBuild: liveDaemonBuild
        ) else {
            return nil
        }
        guard let asset = manifest.assets[archKey] else {
            throw CoreUpdaterError.noMatchingArchAsset(archKey)
        }
        guard let downloadURL = URL(string: asset.downloadUrl),
              let validSha = AppUpdater.extractSha256Hex(from: asset.sha256) else {
            throw CoreUpdaterError.invalidManifestURL
        }
        let htmlURL = manifest.htmlUrl.flatMap(URL.init(string:)) ?? channel.releasePageURL
        return CoreUpdateInfo(
            channel: channel,
            mihomoVersion: manifest.mihomoVersion,
            daemonVersion: manifest.daemonVersion,
            buildNumber: manifest.buildNumber,
            publishedAt: manifest.publishedAt ?? "",
            htmlUrl: htmlURL,
            assetName: asset.name,
            downloadUrl: downloadURL,
            assetSizeBytes: asset.size,
            expectedArchiveSha256: validSha,
            expectedBinarySig: asset.sig
        )
    }

    static func startDownloadAndStage(
        info: CoreUpdateInfo,
        dataDir: String,
        trustedKeysText: String,
        proxyPort: Int?,
        onProgress: @escaping @Sendable (Double) -> Void,
        onFinish: @escaping @Sendable (Result<StagedCorePackage, Error>) -> Void
    ) -> UpdateDownloadHandle {
        let controller = CoreDownloadController(
            info: info,
            dataDir: dataDir,
            trustedKeysText: trustedKeysText,
            initialProxyPort: (proxyPort.map { (1...65535).contains($0) ? $0 : nil }) ?? nil,
            onProgress: onProgress,
            onFinish: onFinish
        )
        controller.start(proxyPort: controller.initialProxyPort)
        return UpdateDownloadHandle {
            controller.cancel()
        }
    }

    static func extractAndVerifyArchive(
        archiveURL: URL,
        expectedArchiveSha256: String,
        expectedBuildNumber: Int,
        dataDir: String,
        trustedKeysText: String
    ) throws -> StagedCorePackage {
        let actualSha = try AppUpdater.sha256Hex(ofFileAt: archiveURL)
        guard actualSha.lowercased() == expectedArchiveSha256.lowercased() else {
            throw CoreUpdaterError.archiveChecksumMismatch
        }

        // Validate archive entries before extraction (reject path traversal or absolute paths).
        let listResult = try runCommand("/usr/bin/tar", args: ["-tzf", archiveURL.path])
        if listResult.exitCode != 0 {
            throw CoreUpdaterError.archiveExtractionFailed(listResult.stderr.isEmpty ? "tar list failed" : listResult.stderr)
        }
        for rawEntry in listResult.stdout.components(separatedBy: .newlines) {
            let entry = rawEntry.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !entry.isEmpty else { continue }
            if entry.hasPrefix("/") || entry.contains("..") {
                throw CoreUpdaterError.unsafeArchivePath(entry)
            }
        }

        let fm = FileManager.default
        let stagingRoot = URL(fileURLWithPath: dataDir)
            .resolvingSymlinksInPath()
            .appendingPathComponent("core-staging", isDirectory: true)
        try fm.createDirectory(at: stagingRoot, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        let stagingDir = stagingRoot.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try fm.createDirectory(at: stagingDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])

        do {
            let extractResult = try runCommand("/usr/bin/tar", args: ["-xzf", archiveURL.path, "-C", stagingDir.path])
            if extractResult.exitCode != 0 {
                throw CoreUpdaterError.archiveExtractionFailed(extractResult.stderr.isEmpty ? "tar extract failed" : extractResult.stderr)
            }

            let binaryURL = stagingDir.appendingPathComponent("egresscoped").resolvingSymlinksInPath()
            let sigURL = stagingDir.appendingPathComponent("egresscoped.sig").resolvingSymlinksInPath()
            let pubURL = stagingDir.appendingPathComponent("egresscoped.pub").resolvingSymlinksInPath()

            guard fm.fileExists(atPath: binaryURL.path) else {
                throw CoreUpdaterError.missingExtractedFile("egresscoped")
            }
            guard fm.fileExists(atPath: sigURL.path) else {
                throw CoreUpdaterError.missingExtractedFile("egresscoped.sig")
            }

            // Strip any quarantine attribute and ensure executable bit.
            _ = removexattr(binaryURL.path, "com.apple.quarantine", 0)
            try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: binaryURL.path)

            let sigText = try String(contentsOf: sigURL, encoding: .utf8)
            let verifiedBuild = try verifyEd25519Signature(
                binaryURL: binaryURL,
                sigText: sigText,
                trustedKeysText: trustedKeysText
            )
            if expectedBuildNumber > 0 && verifiedBuild != expectedBuildNumber {
                throw CoreUpdaterError.buildMismatch(expected: expectedBuildNumber, actual: verifiedBuild)
            }

            return StagedCorePackage(
                stagingDir: stagingDir,
                binaryURL: binaryURL,
                sigURL: sigURL,
                pubURL: fm.fileExists(atPath: pubURL.path) ? pubURL : nil,
                verifiedBuild: verifiedBuild
            )
        } catch {
            try? fm.removeItem(at: stagingDir)
            throw error
        }
    }

    private static func decodeHex(_ hex: String) -> Data? {
        let cleaned = hex.trimmingCharacters(in: .whitespacesAndNewlines)
        guard cleaned.count % 2 == 0, !cleaned.isEmpty else { return nil }
        var data = Data(capacity: cleaned.count / 2)
        var idx = cleaned.startIndex
        while idx < cleaned.endIndex {
            let next = cleaned.index(idx, offsetBy: 2)
            guard let byte = UInt8(cleaned[idx..<next], radix: 16) else { return nil }
            data.append(byte)
            idx = next
        }
        return data
    }

    private static func runCommand(_ executable: String, args: [String]) throws -> (exitCode: Int32, stdout: String, stderr: String) {
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: executable)
        proc.arguments = args
        let outPipe = Pipe()
        let errPipe = Pipe()
        proc.standardOutput = outPipe
        proc.standardError = errPipe
        try proc.run()
        let outData = outPipe.fileHandleForReading.readDataToEndOfFile()
        let errData = errPipe.fileHandleForReading.readDataToEndOfFile()
        proc.waitUntilExit()
        return (
            proc.terminationStatus,
            String(data: outData, encoding: .utf8) ?? "",
            String(data: errData, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        )
    }

    private final class CoreDownloadController: NSObject, URLSessionDownloadDelegate, @unchecked Sendable {
        let info: CoreUpdateInfo
        let dataDir: String
        let trustedKeysText: String
        let initialProxyPort: Int?
        let onProgress: @Sendable (Double) -> Void
        let onFinish: @Sendable (Result<StagedCorePackage, Error>) -> Void

        private let lock = NSLock()
        private var session: URLSession?
        private var task: URLSessionDownloadTask?
        private var cancelled = false
        private var finished = false
        private var wroteBytes = false
        private var didFallbackDirect = false
        private var activeProxyPort: Int?

        init(
            info: CoreUpdateInfo,
            dataDir: String,
            trustedKeysText: String,
            initialProxyPort: Int?,
            onProgress: @escaping @Sendable (Double) -> Void,
            onFinish: @escaping @Sendable (Result<StagedCorePackage, Error>) -> Void
        ) {
            self.info = info
            self.dataDir = dataDir
            self.trustedKeysText = trustedKeysText
            self.initialProxyPort = initialProxyPort
            self.onProgress = onProgress
            self.onFinish = onFinish
            super.init()
        }

        func start(proxyPort: Int?) {
            lock.lock()
            if cancelled || finished {
                lock.unlock()
                return
            }
            activeProxyPort = proxyPort
            let config = CoreUpdater.makeSessionConfiguration(proxyPort: proxyPort, timeout: 30)
            let newSession = URLSession(configuration: config, delegate: self, delegateQueue: nil)
            var req = URLRequest(url: info.downloadUrl)
            req.setValue("Egresscope-macOS/\(AppUpdater.currentVersion)", forHTTPHeaderField: "User-Agent")
            let newTask = newSession.downloadTask(with: req)
            session = newSession
            task = newTask
            lock.unlock()
            newTask.resume()
        }

        func cancel() {
            lock.lock()
            cancelled = true
            let t = task
            let s = session
            task = nil
            session = nil
            lock.unlock()
            t?.cancel()
            s?.invalidateAndCancel()
        }

        private func finishOnce(_ result: Result<StagedCorePackage, Error>, sessionToInvalidate: URLSession) {
            lock.lock()
            if finished {
                lock.unlock()
                sessionToInvalidate.finishTasksAndInvalidate()
                return
            }
            finished = true
            task = nil
            session = nil
            lock.unlock()
            sessionToInvalidate.finishTasksAndInvalidate()
            onFinish(result)
        }

        func urlSession(
            _ session: URLSession,
            downloadTask: URLSessionDownloadTask,
            didWriteData bytesWritten: Int64,
            totalBytesWritten: Int64,
            totalBytesExpectedToWrite: Int64
        ) {
            lock.lock()
            if totalBytesWritten > 0 { wroteBytes = true }
            let isCancelled = cancelled
            lock.unlock()
            guard !isCancelled else { return }

            let expected = totalBytesExpectedToWrite > 0 ? totalBytesExpectedToWrite : info.assetSizeBytes
            if expected > 0 {
                let ratio = min(1.0, max(0.0, Double(totalBytesWritten) / Double(expected)))
                onProgress(ratio)
            }
        }

        func urlSession(
            _ session: URLSession,
            downloadTask: URLSessionDownloadTask,
            didFinishDownloadingTo location: URL
        ) {
            if let http = downloadTask.response as? HTTPURLResponse, !(200..<300).contains(http.statusCode) {
                finishOnce(.failure(CoreUpdaterError.httpStatus(http.statusCode)), sessionToInvalidate: session)
                return
            }

            do {
                let staged = try CoreUpdater.extractAndVerifyArchive(
                    archiveURL: location,
                    expectedArchiveSha256: info.expectedArchiveSha256,
                    expectedBuildNumber: info.buildNumber,
                    dataDir: dataDir,
                    trustedKeysText: trustedKeysText
                )
                try? FileManager.default.removeItem(at: location)
                onProgress(1.0)
                finishOnce(.success(staged), sessionToInvalidate: session)
            } catch {
                try? FileManager.default.removeItem(at: location)
                finishOnce(.failure(error), sessionToInvalidate: session)
            }
        }

        func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
            guard let error else { return }
            let nsError = error as NSError
            if nsError.domain == NSURLErrorDomain && nsError.code == NSURLErrorCancelled {
                finishOnce(.failure(error), sessionToInvalidate: session)
                return
            }

            lock.lock()
            let shouldFallback = !cancelled && !finished && activeProxyPort != nil && !wroteBytes && !didFallbackDirect
            if shouldFallback {
                didFallbackDirect = true
            }
            lock.unlock()

            if shouldFallback {
                session.finishTasksAndInvalidate()
                start(proxyPort: nil)
                return
            }

            finishOnce(.failure(error), sessionToInvalidate: session)
        }
    }
}
