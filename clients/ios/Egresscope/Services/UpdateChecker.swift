import Foundation

struct ReleaseUpdateInfo: Equatable {
    let version: String
    let tagName: String
    let notes: String
    let downloadURL: URL?
    let releasePageURL: URL
    let assetName: String?
    let assetSizeBytes: Int64?
}

enum UpdateChecker {
    private static let latestReleaseAPI = URL(string: "https://api.github.com/repos/Rhythmicc/Egresscope/releases/latest")!
    private static let releasesFallbackURL = URL(string: "https://github.com/Rhythmicc/Egresscope/releases")!

    private struct GitHubRelease: Decodable {
        struct Asset: Decodable {
            let name: String
            let browser_download_url: String
            let size: Int64?
        }
        let tag_name: String
        let html_url: String
        let body: String?
        let assets: [Asset]?
    }

    static var currentVersion: String {
        (Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String) ?? "0.2.0"
    }

    static func checkForUpdate() async throws -> ReleaseUpdateInfo? {
        var req = URLRequest(url: latestReleaseAPI)
        req.timeoutInterval = 15
        req.setValue("application/vnd.github+json", forHTTPHeaderField: "Accept")
        req.setValue("Egresscope-iOS/\(currentVersion)", forHTTPHeaderField: "User-Agent")

        let (data, resp) = try await URLSession.shared.data(for: req)
        guard let http = resp as? HTTPURLResponse, (200..<300).contains(http.statusCode) else {
            throw NSError(domain: "UpdateChecker", code: 1, userInfo: [NSLocalizedDescriptionKey: "GitHub Releases 暂时不可访问"])
        }
        let release = try JSONDecoder().decode(GitHubRelease.self, from: data)
        let remoteVer = normalizeVersion(release.tag_name)
        guard isNewer(remote: remoteVer, current: currentVersion) else {
            return nil
        }

        let assets = release.assets ?? []
        let ipaAsset = assets.first(where: { $0.name.lowercased().hasSuffix("-ios-signed.ipa") })
            ?? assets.first(where: { $0.name.lowercased().hasSuffix(".ipa") })

        let releaseURL = URL(string: release.html_url) ?? releasesFallbackURL
        let dlURL = ipaAsset.flatMap { URL(string: $0.browser_download_url) }

        return ReleaseUpdateInfo(
            version: remoteVer,
            tagName: release.tag_name,
            notes: cleanMarkdown(release.body ?? ""),
            downloadURL: dlURL,
            releasePageURL: releaseURL,
            assetName: ipaAsset?.name,
            assetSizeBytes: ipaAsset?.size
        )
    }

    static func normalizeVersion(_ raw: String) -> String {
        var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        for prefix in ["app-v", "app-", "v", "V"] {
            if s.hasPrefix(prefix) {
                s = String(s.dropFirst(prefix.count))
                break
            }
        }
        return s
    }

    static func isNewer(remote: String, current: String) -> Bool {
        let rParts = remote.split(separator: ".").map { Int($0.prefix(while: \.isNumber)) ?? 0 }
        let cParts = normalizeVersion(current).split(separator: ".").map { Int($0.prefix(while: \.isNumber)) ?? 0 }
        let count = max(rParts.count, cParts.count)
        for i in 0..<count {
            let rv = i < rParts.count ? rParts[i] : 0
            let cv = i < cParts.count ? cParts[i] : 0
            if rv != cv { return rv > cv }
        }
        return false
    }

    private static func cleanMarkdown(_ raw: String) -> String {
        let lines = raw.components(separatedBy: .newlines).map { line -> String in
            var s = line.trimmingCharacters(in: .whitespaces)
            while s.hasPrefix("#") { s.removeFirst() }
            s = s.trimmingCharacters(in: .whitespaces)
            if s.hasPrefix("- ") || s.hasPrefix("* ") {
                s = "• " + s.dropFirst(2)
            }
            s = s.replacingOccurrences(of: "**", with: "")
            s = s.replacingOccurrences(of: "`", with: "")
            return s
        }
        return lines.joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
    }
}
