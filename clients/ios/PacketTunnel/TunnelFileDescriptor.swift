import Darwin
import Foundation
import NetworkExtension

/// Resolves a usable file descriptor for sing-tun on iOS:
/// 1) Primary: duplicates the kernel utun fd owned by NEPacketTunnelFlow (zero-copy, lowest RAM/CPU).
/// 2) Fallback: bridges NEPacketTunnelFlow.readPackets/writePackets over AF_UNIX SOCK_DGRAM socketpair
///    with the exact 4-byte Darwin utun AF header expected by sing-tun.
final class TunnelDescriptorBridge {
    private var bridgeLocalFD: Int32 = -1
    private var stopped = false
    private let queue = DispatchQueue(label: "com.egresscope.ios.tunbridge", qos: .userInitiated)
    private var readSource: DispatchSourceRead?

    /// Returns a file descriptor owned by the caller (Go will dup/manage it; call stop() on tunnel teardown).
    func acquireDescriptor(for packetFlow: NEPacketTunnelFlow) -> Int32? {
        if let rawFD = Self.discoverUtunFD(packetFlow: packetFlow) {
            let dupFD = dup(rawFD)
            if dupFD >= 0 {
                return dupFD
            }
        }
        return startSocketPairFallback(packetFlow: packetFlow)
    }

    func stop() {
        stopped = true
        readSource?.cancel()
        readSource = nil
        if bridgeLocalFD >= 0 {
            close(bridgeLocalFD)
            bridgeLocalFD = -1
        }
    }

    deinit {
        stop()
    }

    // MARK: - Primary: Discover kernel utun fd without private-only dependency

    private static func discoverUtunFD(packetFlow: NEPacketTunnelFlow) -> Int32? {
        // Method 1: Scan open file descriptors using public BSD SYSPROTO_CONTROL + UTUN_OPT_IFNAME.
        // SYSPROTO_CONTROL = 2, UTUN_OPT_IFNAME = 2.
        var nameBuf = [CChar](repeating: 0, count: Int(IFNAMSIZ))
        for fd: Int32 in 3..<1024 {
            var len = socklen_t(nameBuf.count)
            let rc = getsockopt(fd, 2 /* SYSPROTO_CONTROL */, 2 /* UTUN_OPT_IFNAME */, &nameBuf, &len)
            if rc == 0 {
                let ifName = String(cString: nameBuf)
                if ifName.hasPrefix("utun") {
                    return fd
                }
            }
        }

        // Method 2: Fallback KVC lookup on NEPacketTunnelFlow.
        if let num = packetFlow.value(forKeyPath: "socket.fileDescriptor") as? NSNumber {
            let fd = num.int32Value
            if fd >= 0 {
                return fd
            }
        }
        return nil
    }

    // MARK: - Fallback: Public NEPacketTunnelFlow <-> AF_UNIX SOCK_DGRAM bridge

    private func startSocketPairFallback(packetFlow: NEPacketTunnelFlow) -> Int32? {
        var fds: [Int32] = [-1, -1]
        guard socketpair(AF_UNIX, SOCK_DGRAM, 0, &fds) == 0 else {
            return nil
        }

        // Raise datagram socket buffer sizes for smooth throughput under 4096 MTU.
        var bufSize: Int32 = 256 * 1024
        setsockopt(fds[0], SOL_SOCKET, SO_SNDBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
        setsockopt(fds[0], SOL_SOCKET, SO_RCVBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
        setsockopt(fds[1], SOL_SOCKET, SO_SNDBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
        setsockopt(fds[1], SOL_SOCKET, SO_RCVBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))

        let localFD = fds[0]
        let peerFD = fds[1]
        self.bridgeLocalFD = localFD

        // Pump inbound packets: NEPacketTunnelFlow -> localFD (prepend 4-byte Darwin AF header).
        pumpFromPacketFlow(packetFlow, localFD: localFD)

        // Pump outbound packets: localFD -> NEPacketTunnelFlow (strip 4-byte Darwin AF header).
        let src = DispatchSource.makeReadSource(fileDescriptor: localFD, queue: queue)
        var rxBuf = [UInt8](repeating: 0, count: 65536)
        src.setEventHandler { [weak self] in
            guard let self, !self.stopped else { return }
            let n = recv(localFD, &rxBuf, rxBuf.count, 0)
            guard n > 4 else { return }
            let protoVal = UInt32(rxBuf[3])
            let af: NSNumber = (protoVal == UInt32(AF_INET6)) ? NSNumber(value: AF_INET6) : NSNumber(value: AF_INET)
            let payload = Data(rxBuf[4..<n])
            packetFlow.writePackets([payload], withProtocols: [af])
        }
        src.resume()
        self.readSource = src

        return peerFD
    }

    private func pumpFromPacketFlow(_ packetFlow: NEPacketTunnelFlow, localFD: Int32) {
        packetFlow.readPackets { [weak self] packets, protocols in
            guard let self, !self.stopped else { return }
            for (pkt, proto) in zip(packets, protocols) {
                var framed = Data(capacity: 4 + pkt.count)
                let family = UInt8(proto.int32Value & 0xFF)
                framed.append(contentsOf: [0, 0, 0, family])
                framed.append(pkt)
                framed.withUnsafeBytes { raw in
                    if let base = raw.baseAddress {
                        _ = send(localFD, base, raw.count, 0)
                    }
                }
            }
            if !self.stopped {
                self.pumpFromPacketFlow(packetFlow, localFD: localFD)
            }
        }
    }
}
