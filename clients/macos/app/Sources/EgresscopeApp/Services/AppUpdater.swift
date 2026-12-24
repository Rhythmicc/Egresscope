import CFNetwork
import CryptoKit
import Darwin
import Foundation

struct GitHubAssetDTO: Decodable, Sendable, Equatable {
    let name: String
    let size: Int64
    let downloadUrl: String
    let digest: String?

    enum CodingKeys: String, CodingKey {
        case name
        case size
        case downloadUrl = "browser_download_url"
        case digest
    }

    init(name: String, size: Int64 = 0, downloadUrl: String, digest: String? = nil) {
        self.name = name
        self.size = size
        self.downloadUrl = downloadUrl
        self.digest = digest
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        downloadUrl = try c.decodeIfPresent(String.self, forKey: .downloadUrl) ?? ""
        digest = try c.decodeIfPresent(String.self, forKey: .digest)
    }
}

struct GitHubReleaseDTO: Decodable, Sendable {
    let tagName: String
    let name: String
    let body: String
    let htmlUrl: String
    let draft: Bool
    let prerelease: Bool
    let assets: [GitHubAssetDTO]

    enum CodingKeys: String, CodingKey {
        case tagName = "tag_name"
        case name
        case body
        case htmlUrl = "html_url"
        case draft
        case prerelease
        case assets
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        tagName = try c.decodeIfPresent(String.self, forKey: .tagName) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        body = try c.decodeIfPresent(String.self, forKey: .body) ?? ""
        htmlUrl = try c.decodeIfPresent(String.self, forKey: .htmlUrl) ?? ""
        draft = try c.decodeIfPresent(Bool.self, forKey: .draft) ?? false
        prerelease = try c.decodeIfPresent(Bool.self, forKey: .prerelease) ?? false
        assets = try c.decodeIfPresent([GitHubAssetDTO].self, forKey: .assets) ?? []
    }
}

struct AppUpdateInfo: Equatable, Sendable {
    let tagName: String
    let versionName: String
    let title: String
    let releaseNotes: String
    let htmlUrl: URL
    let assetName: String
    let downloadUrl: URL
    let assetSizeBytes: Int64
    let expectedSha256: String?
}

struct AppUpdateState: Equatable {
    var checking: Bool = false
    var checkedOnce: Bool = false
    var upToDate: Bool = false
    var available: AppUpdateInfo? = nil
    var error: String? = nil
    var downloading: Bool = false
    var downloadProgress: Double? = nil
    var downloadedDMGPath: String? = nil
    var dismissedBannerTag: String? = nil
}

enum AppUpdaterError: LocalizedError, Equatable {
    case httpStatus(Int)
    case invalidReleaseURL
    case noMatchingMacOSAsset
    case checksumMismatch
    case invalidDownloadResponse

    var errorDescription: String? {
        switch self {
        case .httpStatus(let code):
            return "GitHub Releases 暂时不可访问（HTTP \(code)）"
        case .invalidReleaseURL:
            return "发布页下载地址无效"
        case .noMatchingMacOSAsset:
            return "发布页未找到适用于当前 Mac 架构的安装包（.dmg）"
        case .checksumMismatch:
            return "安装包 SHA-256 校验失败，请重试下载"
        case .invalidDownloadResponse:
            return "下载响应异常，请重试或改用浏览器下载"
        }
    }
}

final class UpdateDownloadHandle: @unchecked Sendable {
    private let cancelHandler: () -> Void

    init(cancelHandler: @escaping () -> Void) {
        self.cancelHandler = cancelHandler
    }

    func cancel() {
        cancelHandler()
    }
}

enum AppUpdater {
    static let latestReleaseAPI = URL(string: "https://api.github.com/repos/Rhythmicc/Egresscope/releases/latest")!
    static let releasesFallbackURL = URL(string: "https://github.com/Rhythmicc/Egresscope/releases/latest")!
    static let autoCheckDefaultsKey = "egresscope.autoCheckUpdates"

    static var autoCheckUpdatesDefault: Bool {
        if UserDefaults.standard.object(forKey: autoCheckDefaultsKey) == nil {
            return true
        }
        return UserDefaults.standard.bool(forKey: autoCheckDefaultsKey)
    }

    static var currentVersion: String {
        let raw = (Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String)?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return raw.isEmpty ? "0.2.2" : raw
    }

    static var currentBuild: String {
        (Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String)?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    static var isAppleSiliconHost: Bool {
        #if arch(arm64)
        return true
        #else
        var translated: Int32 = 0
        var size = MemoryLayout<Int32>.size
        if sysctlbyname("sysctl.proc_translated", &translated, &size, nil, 0) == 0 {
            return translated == 1
        }
        return false
        #endif
    }

    static var hostArchLabel: String {
        isAppleSiliconHost ? "Apple Silicon (arm64)" : "Intel (x86_64)"
    }

    static func normalizeVersion(_ raw: String) -> String {
        var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if s.lowercased().hasPrefix("app-") {
            s = String(s.dropFirst(4))
        }
        if s.hasPrefix("v") || s.hasPrefix("V") {
            s = String(s.dropFirst(1))
        }
        if let dashIdx = s.firstIndex(of: "-"), dashIdx > s.startIndex {
            s = String(s[..<dashIdx])
        }
        return s.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    static func isNewerVersion(remote: String, current: String) -> Bool {
        let rNorm = normalizeVersion(remote)
        let cNorm = normalizeVersion(current)
        guard !rNorm.isEmpty else { return false }
        let rParts = rNorm.split(separator: ".").map { Int($0.prefix(while: \.isNumber)) ?? 0 }
        let cParts = cNorm.split(separator: ".").map { Int($0.prefix(while: \.isNumber)) ?? 0 }
        let count = max(rParts.count, cParts.count)
        for i in 0..<count {
            let rv = i < rParts.count ? rParts[i] : 0
            let cv = i < cParts.count ? cParts[i] : 0
            if rv != cv {
                return rv > cv
            }
        }
        return false
    }

    static func extractSha256Hex(from digest: String?) -> String? {
        guard var value = digest?.trimmingCharacters(in: .whitespacesAndNewlines), !value.isEmpty else {
            return nil
        }
        if value.lowercased().hasPrefix("sha256:") {
            value = String(value.dropFirst(7)).trimmingCharacters(in: .whitespacesAndNewlines)
        }
        let lower = value.lowercased()
        guard lower.count == 64, lower.allSatisfy({ $0.isHexDigit }) else {
            return nil
        }
        return lower
    }

    static func parseSha256FromChecksums(_ text: String, assetName: String) -> String? {
        let target = assetName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !target.isEmpty else { return nil }
        for line in text.components(separatedBy: .newlines) {
            let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty else { continue }
            let parts = trimmed.split(maxSplits: 1, omittingEmptySubsequences: true) { $0 == " " || $0 == "\t" }
            guard parts.count == 2 else { continue }
            let hashPart = String(parts[0])
            var namePart = String(parts[1]).trimmingCharacters(in: .whitespaces)
            if namePart.hasPrefix("*") {
                namePart = String(namePart.dropFirst())
            }
            if namePart == target || URL(fileURLWithPath: namePart).lastPathComponent == target {
                if let valid = extractSha256Hex(from: hashPart) {
                    return valid
                }
            }
        }
        return nil
    }

    static func selectMacOSAsset(assets: [GitHubAssetDTO], preferArm64: Bool) -> GitHubAssetDTO? {
        let dmgs = assets.filter {
            $0.name.lowercased().hasSuffix(".dmg")
                && !$0.downloadUrl.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        }
        guard !dmgs.isEmpty else { return nil }

        if preferArm64 {
            if let hit = dmgs.first(where: { $0.name.localizedCaseInsensitiveContains("macos-arm64") }) {
                return hit
            }
            if let hit = dmgs.first(where: { $0.name.localizedCaseInsensitiveContains("macos-universal") }) {
                return hit
            }
            if let hit = dmgs.first(where: { $0.name.localizedCaseInsensitiveContains("arm64") }) {
                return hit
            }
            if let hit = dmgs.first(where: { !$0.name.localizedCaseInsensitiveContains("x86_64") }) {
                return hit
            }
            return dmgs.first
        } else {
            if let hit = dmgs.first(where: { $0.name.localizedCaseInsensitiveContains("macos-universal") }) {
                return hit
            }
            if let hit = dmgs.first(where: {
                $0.name.localizedCaseInsensitiveContains("macos-x86_64")
                    || $0.name.localizedCaseInsensitiveContains("x86_64")
            }) {
                return hit
            }
            return dmgs.first(where: { !$0.name.localizedCaseInsensitiveContains("arm64") })
        }
    }

    static func sha256Hex(ofFileAt url: URL) throws -> String {
        let handle = try FileHandle(forReadingFrom: url)
        defer { try? handle.close() }
        var hasher = SHA256()
        let chunkSize = 1024 * 1024
        while true {
            let chunk = try handle.read(upToCount: chunkSize) ?? Data()
            if chunk.isEmpty { break }
            hasher.update(data: chunk)
        }
        return hasher.finalize().map { String(format: "%02x", $0) }.joined()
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
                throw AppUpdaterError.invalidDownloadResponse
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

    static func checkForUpdate(
        currentVersion: String = AppUpdater.currentVersion,
        proxyPort: Int?,
        preferArm64: Bool = AppUpdater.isAppleSiliconHost
    ) async throws -> AppUpdateInfo? {
        var req = URLRequest(url: latestReleaseAPI)
        req.timeoutInterval = 15
        req.setValue("application/vnd.github+json", forHTTPHeaderField: "Accept")
        req.setValue("Egresscope-macOS/\(currentVersion)", forHTTPHeaderField: "User-Agent")

        let (data, http) = try await fetchDataWithProxyFallback(request: req, proxyPort: proxyPort, timeout: 15)
        guard (200..<300).contains(http.statusCode) else {
            throw AppUpdaterError.httpStatus(http.statusCode)
        }

        let release = try JSONDecoder().decode(GitHubReleaseDTO.self, from: data)
        let remoteVer = normalizeVersion(release.tagName)
        guard !remoteVer.isEmpty, isNewerVersion(remote: remoteVer, current: currentVersion) else {
            return nil
        }

        guard let dmgAsset = selectMacOSAsset(assets: release.assets, preferArm64: preferArm64) else {
            throw AppUpdaterError.noMatchingMacOSAsset
        }
        guard let downloadURL = URL(string: dmgAsset.downloadUrl) else {
            throw AppUpdaterError.invalidReleaseURL
        }

        var expectedSha = extractSha256Hex(from: dmgAsset.digest)
        if expectedSha == nil,
           let checksumAsset = release.assets.first(where: { $0.name.caseInsensitiveCompare("SHA256SUMS.txt") == .orderedSame }),
           let checksumURL = URL(string: checksumAsset.downloadUrl) {
            var sumReq = URLRequest(url: checksumURL)
            sumReq.timeoutInterval = 10
            sumReq.setValue("Egresscope-macOS/\(currentVersion)", forHTTPHeaderField: "User-Agent")
            if let (sumData, sumHttp) = try? await fetchDataWithProxyFallback(request: sumReq, proxyPort: proxyPort, timeout: 10),
               (200..<300).contains(sumHttp.statusCode),
               let text = String(data: sumData, encoding: .utf8) {
                expectedSha = parseSha256FromChecksums(text, assetName: dmgAsset.name)
            }
        }

        let htmlURL = URL(string: release.htmlUrl) ?? releasesFallbackURL
        let title = release.name.trimmingCharacters(in: .whitespacesAndNewlines)

        return AppUpdateInfo(
            tagName: release.tagName,
            versionName: remoteVer,
            title: title.isEmpty ? "Egresscope v\(remoteVer)" : title,
            releaseNotes: release.body.trimmingCharacters(in: .whitespacesAndNewlines),
            htmlUrl: htmlURL,
            assetName: dmgAsset.name,
            downloadUrl: downloadURL,
            assetSizeBytes: dmgAsset.size,
            expectedSha256: expectedSha
        )
    }

    static func startDownload(
        info: AppUpdateInfo,
        proxyPort: Int?,
        onProgress: @escaping @Sendable (Double) -> Void,
        onFinish: @escaping @Sendable (Result<URL, Error>) -> Void
    ) -> UpdateDownloadHandle {
        let controller = DownloadController(
            info: info,
            initialProxyPort: (proxyPort.map { (1...65535).contains($0) ? $0 : nil }) ?? nil,
            onProgress: onProgress,
            onFinish: onFinish
        )
        controller.start(proxyPort: controller.initialProxyPort)
        return UpdateDownloadHandle {
            controller.cancel()
        }
    }

    private final class DownloadController: NSObject, URLSessionDownloadDelegate, @unchecked Sendable {
        let info: AppUpdateInfo
        let initialProxyPort: Int?
        let onProgress: @Sendable (Double) -> Void
        let onFinish: @Sendable (Result<URL, Error>) -> Void

        private let lock = NSLock()
        private var session: URLSession?
        private var task: URLSessionDownloadTask?
        private var cancelled = false
        private var finished = false
        private var wroteBytes = false
        private var didFallbackDirect = false
        private var activeProxyPort: Int?

        init(
            info: AppUpdateInfo,
            initialProxyPort: Int?,
            onProgress: @escaping @Sendable (Double) -> Void,
            onFinish: @escaping @Sendable (Result<URL, Error>) -> Void
        ) {
            self.info = info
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
            let config = AppUpdater.makeSessionConfiguration(proxyPort: proxyPort, timeout: 30)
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

        private func finishOnce(_ result: Result<URL, Error>, sessionToInvalidate: URLSession) {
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
                finishOnce(.failure(AppUpdaterError.httpStatus(http.statusCode)), sessionToInvalidate: session)
                return
            }

            do {
                if let expectedSha = info.expectedSha256 {
                    let actualSha = try AppUpdater.sha256Hex(ofFileAt: location)
                    if actualSha.lowercased() != expectedSha.lowercased() {
                        try? FileManager.default.removeItem(at: location)
                        finishOnce(.failure(AppUpdaterError.checksumMismatch), sessionToInvalidate: session)
                        return
                    }
                }

                let sanitizedName = URL(fileURLWithPath: info.assetName).lastPathComponent
                let fileName = sanitizedName.isEmpty ? "Egresscope-\(info.versionName).dmg" : sanitizedName
                let fm = FileManager.default
                let downloadsDir = fm.urls(for: .downloadsDirectory, in: .userDomainMask).first
                let targetDir: URL
                if let downloadsDir, fm.isWritableFile(atPath: downloadsDir.path) {
                    targetDir = downloadsDir
                } else {
                    targetDir = fm.temporaryDirectory
                }
                let destination = targetDir.appendingPathComponent(fileName)
                if fm.fileExists(atPath: destination.path) {
                    try fm.removeItem(at: destination)
                }
                try fm.moveItem(at: location, to: destination)
                onProgress(1.0)
                finishOnce(.success(destination), sessionToInvalidate: session)
            } catch {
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
