import AppKit
import SwiftUI

enum MenuBarDisplayStyle: String, CaseIterable, Identifiable {
    case iconAndSpeed = "icon_speed"
    case iconFlagAndSpeed = "icon_flag_speed"
    case iconOnly = "icon_only"

    static let defaultsKey = "egresscope.menuBarStyle"

    var id: String { rawValue }

    var title: String {
        switch self {
        case .iconAndSpeed: return "图标 + 实时网速"
        case .iconFlagAndSpeed: return "图标 + 出口国旗 + 网速"
        case .iconOnly: return "仅状态图标"
        }
    }

    var showsLiveSpeed: Bool {
        self != .iconOnly
    }

    static func resolve(_ raw: String) -> MenuBarDisplayStyle {
        MenuBarDisplayStyle(rawValue: raw) ?? .iconAndSpeed
    }
}

enum MenuBarSpeedFormatter {
    /// Formats bytes/sec into a compact, fixed-budget rate string (<= 9 chars)
    /// so stacked menu bar speeds never cause horizontal jitter.
    static func format(_ bytesPerSec: Int64) -> String {
        let clamped = max(0, bytesPerSec)
        if clamped == 0 {
            return "0 B/s"
        }
        if clamped < 1024 {
            return "\(clamped) B/s"
        }
        let kb = Double(clamped) / 1024.0
        if kb < 99.95 {
            return String(format: "%.1f KB/s", kb)
        }
        if kb < 999.5 {
            return String(format: "%.0f KB/s", kb)
        }
        let mb = kb / 1024.0
        if mb < 99.95 {
            return String(format: "%.1f MB/s", mb)
        }
        if mb < 999.5 {
            return String(format: "%.0f MB/s", mb)
        }
        let gb = mb / 1024.0
        if gb < 99.95 {
            return String(format: "%.1f GB/s", gb)
        }
        return String(format: "%.0f GB/s", gb)
    }
}

enum MenuBarVisualState: Equatable, Hashable {
    case disconnected
    case tailscaleOnly
    case systemProxy
    case tunProxy(gateway: Bool)

    var isActive: Bool {
        self != .disconnected
    }

    static func resolve(connected: Bool, status: DaemonStatus) -> MenuBarVisualState {
        guard connected && status.running else {
            return .disconnected
        }
        if status.proxyRunning {
            let fullTunActive = status.tunInterfaceActive && status.tunScope != "tailscale"
            if fullTunActive {
                return .tunProxy(gateway: status.gatewayActive)
            }
            return .systemProxy
        }
        if status.settings.tailscale.enabled {
            return .tailscaleOnly
        }
        return .disconnected
    }
}

enum MenuBarStatusRenderer {
    static let barHeight: CGFloat = 22
    static let iconOnlyWidth: CGFloat = 20
    static let iconAndSpeedWidth: CGFloat = 80
    static let iconFlagAndSpeedWidth: CGFloat = 98

    private static let speedFont = NSFont.monospacedDigitSystemFont(ofSize: 9.2, weight: .semibold)
    private static let arrowFont = NSFont.systemFont(ofSize: 8.6, weight: .bold)
    private static let badgeEmojiFont = NSFont.systemFont(ofSize: 12.0, weight: .medium)
    private static let badgeTextFont = NSFont.systemFont(ofSize: 10.0, weight: .bold)

    private struct CacheKey: Equatable {
        let style: MenuBarDisplayStyle
        let visualState: MenuBarVisualState
        let upText: String
        let downText: String
        let upActive: Bool
        let downActive: Bool
        let badge: String
        let isDark: Bool
    }

    private static let cacheLock = NSLock()
    private static var lastCacheKey: CacheKey?
    private static var lastCachedImage: NSImage?

    static func renderImage(
        style: MenuBarDisplayStyle,
        visualState: MenuBarVisualState,
        upBytesPerSec: Int64,
        downBytesPerSec: Int64,
        flagBadge: String? = nil
    ) -> NSImage {
        let trimmedBadge = flagBadge?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let useColorFlag = (style == .iconFlagAndSpeed && !trimmedBadge.isEmpty)
        let upText = MenuBarSpeedFormatter.format(visualState.isActive ? upBytesPerSec : 0)
        let downText = MenuBarSpeedFormatter.format(visualState.isActive ? downBytesPerSec : 0)
        let isDark = useColorFlag && (NSApp?.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua)
        let key = CacheKey(
            style: style,
            visualState: visualState,
            upText: style == .iconOnly ? "" : upText,
            downText: style == .iconOnly ? "" : downText,
            upActive: style != .iconOnly && visualState.isActive && upBytesPerSec > 0,
            downActive: style != .iconOnly && visualState.isActive && downBytesPerSec > 0,
            badge: useColorFlag ? trimmedBadge : "",
            isDark: isDark
        )
        cacheLock.lock()
        if lastCacheKey == key, let cached = lastCachedImage {
            cacheLock.unlock()
            return cached
        }
        cacheLock.unlock()

        let width: CGFloat = {
            switch style {
            case .iconOnly: return iconOnlyWidth
            case .iconAndSpeed: return iconAndSpeedWidth
            case .iconFlagAndSpeed: return iconFlagAndSpeedWidth
            }
        }()

        let size = NSSize(width: width, height: barHeight)
        let image = NSImage(size: size, flipped: false) { rect in
            let inkBase: NSColor = useColorFlag ? .labelColor : .black

            // 1. Draw crisp 16x16 Egresscope brand status mark
            let iconSize: CGFloat = 16
            let iconX: CGFloat = (style == .iconOnly) ? (rect.width - iconSize) * 0.5 : 1
            let iconRect = NSRect(x: iconX, y: (rect.height - iconSize) * 0.5, width: iconSize, height: iconSize)
            drawBrandGlyph(in: iconRect, state: visualState, inkBase: inkBase)

            guard style != .iconOnly else {
                return true
            }

            var cursorX = iconRect.maxX + 4

            // 2. Optional exit country flag / mode badge
            if style == .iconFlagAndSpeed {
                let badgeSlotWidth: CGFloat = 15
                if !trimmedBadge.isEmpty {
                    let isEmoji = trimmedBadge.unicodeScalars.contains { $0.properties.isEmojiPresentation || ($0.value >= 0x1F1E6 && $0.value <= 0x1F1FF) }
                    let font = isEmoji ? badgeEmojiFont : badgeTextFont
                    let attrs: [NSAttributedString.Key: Any] = [
                        .font: font,
                        .foregroundColor: inkBase.withAlphaComponent(visualState.isActive ? 0.96 : 0.45)
                    ]
                    let str = NSAttributedString(string: trimmedBadge, attributes: attrs)
                    let strSize = str.size()
                    let drawPoint = NSPoint(
                        x: cursorX + (badgeSlotWidth - strSize.width) * 0.5,
                        y: (rect.height - strSize.height) * 0.5 + (isEmoji ? -0.5 : 0.0)
                    )
                    str.draw(at: drawPoint)
                }
                cursorX += badgeSlotWidth + 3
            }

            // 3. Stacked two-line monospaced upload / download speed (fixed width, zero jitter)
            let speedColWidth = rect.width - cursorX - 1
            let upAlpha: CGFloat = !visualState.isActive ? 0.40 : (upBytesPerSec > 0 ? 0.96 : 0.52)
            let downAlpha: CGFloat = !visualState.isActive ? 0.40 : (downBytesPerSec > 0 ? 1.0 : 0.58)

            drawSpeedRow(
                arrow: "↑",
                value: upText,
                in: NSRect(x: cursorX, y: 11.0, width: speedColWidth, height: 10.0),
                color: inkBase.withAlphaComponent(upAlpha)
            )
            drawSpeedRow(
                arrow: "↓",
                value: downText,
                in: NSRect(x: cursorX, y: 1.0, width: speedColWidth, height: 10.0),
                color: inkBase.withAlphaComponent(downAlpha)
            )
            return true
        }
        image.isTemplate = !useColorFlag
        cacheLock.lock()
        lastCacheKey = key
        lastCachedImage = image
        cacheLock.unlock()
        return image
    }

    private static func drawBrandGlyph(in rect: NSRect, state: MenuBarVisualState, inkBase: NSColor) {
        let cx = rect.midX
        let cy = rect.midY
        let r: CGFloat = 5.6
        let ringAlpha: CGFloat = state.isActive ? 1.0 : 0.40

        NSGraphicsContext.saveGraphicsState()
        defer { NSGraphicsContext.restoreGraphicsState() }

        // Outer open ring matching Egresscope logo (gap in upper-right quadrant for arrow)
        let ring = NSBezierPath()
        ring.appendArc(
            withCenter: NSPoint(x: cx, y: cy),
            radius: r,
            startAngle: 95,
            endAngle: 355,
            clockwise: false
        )
        ring.lineWidth = 1.55
        ring.lineCapStyle = .round
        if case .tailscaleOnly = state {
            ring.setLineDash([2.2, 1.7], count: 2, phase: 0)
        }
        inkBase.withAlphaComponent(ringAlpha).setStroke()
        ring.stroke()

        // Signature top-right corner egress arrow (╭─↗)
        let tip = NSPoint(x: cx + r * 0.96, y: cy + r * 0.96)
        let arrow = NSBezierPath()
        arrow.move(to: NSPoint(x: cx + r * 0.22, y: tip.y))
        arrow.line(to: tip)
        arrow.line(to: NSPoint(x: tip.x, y: cy + r * 0.22))
        arrow.lineWidth = 1.55
        arrow.lineCapStyle = .round
        arrow.lineJoinStyle = .round
        inkBase.withAlphaComponent(ringAlpha).setStroke()
        arrow.stroke()

        // Center semantic state indicator
        switch state {
        case .tunProxy(let gateway):
            let dotR: CGFloat = 2.05
            let dot = NSBezierPath(ovalIn: NSRect(x: cx - dotR, y: cy - dotR, width: dotR * 2, height: dotR * 2))
            inkBase.withAlphaComponent(1.0).setFill()
            dot.fill()
            if gateway {
                // Subtle bottom-right beacon dot indicating LAN Gateway active
                let bR: CGFloat = 1.35
                let beacon = NSBezierPath(ovalIn: NSRect(x: rect.maxX - bR * 2.1, y: rect.minY + 0.6, width: bR * 2, height: bR * 2))
                inkBase.withAlphaComponent(0.95).setFill()
                beacon.fill()
            }

        case .systemProxy:
            let dotR: CGFloat = 1.9
            let hollow = NSBezierPath(ovalIn: NSRect(x: cx - dotR, y: cy - dotR, width: dotR * 2, height: dotR * 2))
            hollow.lineWidth = 1.25
            inkBase.withAlphaComponent(1.0).setStroke()
            hollow.stroke()

        case .tailscaleOnly:
            let dotR: CGFloat = 1.85
            let dot = NSBezierPath(ovalIn: NSRect(x: cx - dotR, y: cy - dotR, width: dotR * 2, height: dotR * 2))
            inkBase.withAlphaComponent(0.92).setFill()
            dot.fill()

        case .disconnected:
            let slash = NSBezierPath()
            slash.move(to: NSPoint(x: rect.minX + 2.2, y: rect.maxY - 2.2))
            slash.line(to: NSPoint(x: rect.maxX - 2.2, y: rect.minY + 2.2))
            slash.lineWidth = 1.45
            slash.lineCapStyle = .round
            inkBase.withAlphaComponent(0.72).setStroke()
            slash.stroke()
        }
    }

    private static func drawSpeedRow(arrow: String, value: String, in rect: NSRect, color: NSColor) {
        let arrowAttrs: [NSAttributedString.Key: Any] = [
            .font: arrowFont,
            .foregroundColor: color.withAlphaComponent(color.alphaComponent * 0.85)
        ]
        let arrowStr = NSAttributedString(string: arrow, attributes: arrowAttrs)
        let arrowSz = arrowStr.size()
        arrowStr.draw(at: NSPoint(x: rect.minX, y: rect.minY + (rect.height - arrowSz.height) * 0.5))

        let para = NSMutableParagraphStyle()
        para.alignment = .right
        para.lineBreakMode = .byClipping
        let valAttrs: [NSAttributedString.Key: Any] = [
            .font: speedFont,
            .foregroundColor: color,
            .paragraphStyle: para
        ]
        let valStr = NSAttributedString(string: value, attributes: valAttrs)
        let valSz = valStr.size()
        let valRect = NSRect(
            x: rect.minX + 7.5,
            y: rect.minY + (rect.height - valSz.height) * 0.5,
            width: max(0, rect.width - 7.5),
            height: valSz.height
        )
        valStr.draw(in: valRect)
    }

    /// Extracts a leading regional-indicator flag emoji (e.g. "🇺🇸") from a node/group name if present.
    static func leadingFlagEmoji(in text: String?) -> String? {
        guard let text else { return nil }
        let scalars = Array(text.trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars)
        guard scalars.count >= 2,
              scalars[0].value >= 0x1F1E6, scalars[0].value <= 0x1F1FF,
              scalars[1].value >= 0x1F1E6, scalars[1].value <= 0x1F1FF else {
            return nil
        }
        var view = String.UnicodeScalarView()
        view.append(scalars[0])
        view.append(scalars[1])
        return String(view)
    }
}

struct MenuBarExtraLabelView: View {
    @ObservedObject var appState: AppState
    @ObservedObject var speedStore: MenuBarSpeedStore
    @AppStorage(MenuBarDisplayStyle.defaultsKey) private var styleRaw: String = MenuBarDisplayStyle.iconAndSpeed.rawValue

    private var style: MenuBarDisplayStyle {
        MenuBarDisplayStyle.resolve(styleRaw)
    }

    private var visualState: MenuBarVisualState {
        MenuBarVisualState.resolve(connected: appState.connected, status: appState.status)
    }

    private var resolvedFlagBadge: String? {
        guard style == .iconFlagAndSpeed else { return nil }
        switch visualState {
        case .disconnected:
            return "—"
        case .tailscaleOnly:
            return "🔗"
        case .systemProxy, .tunProxy:
            if appState.status.settings.mode == "direct" {
                return "直"
            }
            if let code = appState.status.egress?.countryCode, !code.isEmpty {
                return EgressFormat.flagEmoji(for: code)
            }
            if let flag = MenuBarStatusRenderer.leadingFlagEmoji(in: appState.activeSelectedNodeName) {
                return flag
            }
            return "🌐"
        }
    }

    var body: some View {
        let image = MenuBarStatusRenderer.renderImage(
            style: style,
            visualState: visualState,
            upBytesPerSec: speedStore.up,
            downBytesPerSec: speedStore.down,
            flagBadge: resolvedFlagBadge
        )
        Image(nsImage: image)
            .accessibilityLabel("Egresscope")
    }
}
