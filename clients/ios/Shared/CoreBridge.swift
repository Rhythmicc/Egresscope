import Foundation
import EgresscopeCore

struct CoreStartResult: Decodable {
    let ok: Bool
    let port: Int?
    let token: String?
    let mode: String?
    let error: String?
}

struct CoreOpResult: Decodable {
    let ok: Bool
    let error: String?
}

enum CoreBridgeError: LocalizedError {
    case failed(String)

    var errorDescription: String? {
        switch self {
        case .failed(let msg): return msg
        }
    }
}

/// Thread-safe Swift facade over the statically linked Go EgresscopeCore CGo archive.
enum CoreBridge {
    private static func consumeCString(_ ptr: UnsafeMutablePointer<CChar>?) -> String {
        guard let ptr else { return "" }
        defer { EgresscopeFreeString(ptr) }
        return String(cString: ptr)
    }

    static var version: String {
        consumeCString(EgresscopeVersion())
    }

    @discardableResult
    static func startDaemon(
        dataDir: String,
        coreDir: String,
        ipcPort: Int = AppGroupConfig.defaultIPCPort,
        isExtension: Bool
    ) throws -> CoreStartResult {
        let raw = dataDir.withCString { dPtr in
            coreDir.withCString { cPtr in
                consumeCString(
                    EgresscopeStartDaemon(
                        UnsafeMutablePointer(mutating: dPtr),
                        UnsafeMutablePointer(mutating: cPtr),
                        CInt(ipcPort),
                        isExtension ? 1 : 0
                    )
                )
            }
        }
        guard let data = raw.data(using: .utf8),
              let parsed = try? JSONDecoder().decode(CoreStartResult.self, from: data) else {
            throw CoreBridgeError.failed("无法解析内核启动结果: \(raw)")
        }
        guard parsed.ok else {
            throw CoreBridgeError.failed(parsed.error ?? "内核启动失败")
        }
        return parsed
    }

    static func stopDaemon() {
        EgresscopeStopDaemon()
    }

    static func attachVpnFd(_ fd: Int32) throws {
        let raw = consumeCString(EgresscopeAttachVpnFd(CInt(fd)))
        guard let data = raw.data(using: .utf8),
              let parsed = try? JSONDecoder().decode(CoreOpResult.self, from: data) else {
            throw CoreBridgeError.failed("无法解析 TUN 挂载结果: \(raw)")
        }
        guard parsed.ok else {
            throw CoreBridgeError.failed(parsed.error ?? "挂载 TUN 失败")
        }
    }

    static func detachVpnFd() {
        _ = consumeCString(EgresscopeDetachVpnFd())
    }
}
