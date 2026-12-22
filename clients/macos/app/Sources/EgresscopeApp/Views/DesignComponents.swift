import AppKit
import SwiftUI

enum EgressTheme {
    static let accent = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.231, green: 0.510, blue: 0.965, alpha: 1)
                    : NSColor(srgbRed: 0.145, green: 0.388, blue: 0.922, alpha: 1)
    })

    static let accentHover = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.376, green: 0.647, blue: 0.980, alpha: 1)
                    : NSColor(srgbRed: 0.114, green: 0.306, blue: 0.847, alpha: 1)
    })

    static let accentSoft = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.231, green: 0.510, blue: 0.965, alpha: 0.16)
                    : NSColor(srgbRed: 0.145, green: 0.388, blue: 0.922, alpha: 0.10)
    })

    static let accentFillTop = accent
    static let accentFillBottom = accent

    static let destructive = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.973, green: 0.443, blue: 0.443, alpha: 1)
                    : NSColor(srgbRed: 0.863, green: 0.149, blue: 0.149, alpha: 1)
    })

    static let accentText = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.486, green: 0.702, blue: 1.0, alpha: 1)
                    : NSColor(srgbRed: 0.114, green: 0.306, blue: 0.847, alpha: 1)
    })

    static let teal = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.204, green: 0.827, blue: 0.600, alpha: 1)
                    : NSColor(srgbRed: 0.020, green: 0.588, blue: 0.412, alpha: 1)
    })

    static let primaryText = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.957, green: 0.961, blue: 0.969, alpha: 1)
                    : NSColor(srgbRed: 0.078, green: 0.086, blue: 0.106, alpha: 1)
    })

    static let secondaryText = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.612, green: 0.639, blue: 0.698, alpha: 1)
                    : NSColor(srgbRed: 0.373, green: 0.400, blue: 0.451, alpha: 1)
    })

    static let tertiaryText = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.420, green: 0.447, blue: 0.502, alpha: 1)
                    : NSColor(srgbRed: 0.541, green: 0.569, blue: 0.620, alpha: 1)
    })

    static let surface = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.094, green: 0.098, blue: 0.118, alpha: 1)
                    : NSColor(srgbRed: 1.0, green: 1.0, blue: 1.0, alpha: 1)
    })

    static let solidSurface = surface

    static let elevatedSurface = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.122, green: 0.129, blue: 0.153, alpha: 1)
                    : NSColor(srgbRed: 1.0, green: 1.0, blue: 1.0, alpha: 1)
    })

    static let controlSurface = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.125, green: 0.133, blue: 0.161, alpha: 1)
                    : NSColor(srgbRed: 0.953, green: 0.956, blue: 0.965, alpha: 1)
    })

    static let hoverSurface = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(white: 1.0, alpha: 0.055)
                    : NSColor(srgbRed: 0.059, green: 0.090, blue: 0.165, alpha: 0.045)
    })

    static let canvas = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.055, green: 0.059, blue: 0.071, alpha: 1)
                    : NSColor(srgbRed: 0.965, green: 0.966, blue: 0.973, alpha: 1)
    })

    static let sidebarCanvas = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(srgbRed: 0.075, green: 0.078, blue: 0.094, alpha: 1)
                    : NSColor(srgbRed: 0.984, green: 0.985, blue: 0.989, alpha: 1)
    })

    static let bentoSurface = surface

    static let bentoInsetSurface = controlSurface

    static let border = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(white: 1.0, alpha: 0.085)
                    : NSColor(srgbRed: 0.059, green: 0.090, blue: 0.165, alpha: 0.085)
    })

    static let controlBorder = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(white: 1.0, alpha: 0.13)
                    : NSColor(srgbRed: 0.059, green: 0.090, blue: 0.165, alpha: 0.13)
    })

    static let divider = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(white: 1.0, alpha: 0.075)
                    : NSColor(srgbRed: 0.059, green: 0.090, blue: 0.165, alpha: 0.075)
    })

    static let specularTop = Color(nsColor: NSColor(name: nil) { appearance in
        let dark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        return dark ? NSColor(white: 1.0, alpha: 0.09)
                    : NSColor(srgbRed: 0.059, green: 0.090, blue: 0.165, alpha: 0.085)
    })

    static let inset: CGFloat = 22
    static let radius: CGFloat = 14
    static let contentWidth: CGFloat = 1240
}

private struct ForceSolidFallbackKey: EnvironmentKey {
    static let defaultValue: Bool = false
}

private struct IsOffscreenPreviewKey: EnvironmentKey {
    static let defaultValue: Bool = false
}

extension EnvironmentValues {
    var egressForceSolidFallback: Bool {
        get { self[ForceSolidFallbackKey.self] }
        set { self[ForceSolidFallbackKey.self] = newValue }
    }

    var egressIsOffscreenPreview: Bool {
        get { self[IsOffscreenPreviewKey.self] }
        set { self[IsOffscreenPreviewKey.self] = newValue }
    }
}

struct VisualEffectBackdrop: NSViewRepresentable {
    let material: NSVisualEffectView.Material
    var blendingMode: NSVisualEffectView.BlendingMode = .behindWindow
    var state: NSVisualEffectView.State = .active

    func makeNSView(context: Context) -> NSVisualEffectView {
        let view = NSVisualEffectView()
        view.material = material
        view.blendingMode = blendingMode
        view.state = state
        return view
    }

    func updateNSView(_ nsView: NSVisualEffectView, context: Context) {
        nsView.material = material
        nsView.blendingMode = blendingMode
        nsView.state = state
    }
}

private final class DraggableWindowNSView: NSView {
    override var mouseDownCanMoveWindow: Bool { true }
}

struct WindowDragHandle: NSViewRepresentable {
    func makeNSView(context: Context) -> NSView {
        DraggableWindowNSView()
    }

    func updateNSView(_ nsView: NSView, context: Context) {}
}

struct WindowCanvasBackdrop: View {
    var body: some View {
        EgressTheme.canvas
            .ignoresSafeArea()
    }
}

struct AmbientCanvasBackground: View {
    var body: some View {
        EgressTheme.canvas
            .ignoresSafeArea()
    }
}

struct PageHeading<Trailing: View>: View {
    let title: String
    var subtitle: String? = nil
    @ViewBuilder let trailing: Trailing

    var body: some View {
        HStack(alignment: .center, spacing: 16) {
            VStack(alignment: .leading, spacing: 4) {
                Text(title)
                    .font(.system(size: 28, weight: .semibold, design: .rounded))
                    .foregroundStyle(EgressTheme.primaryText)
                    .tracking(-0.6)
                    .accessibilityAddTraits(.isHeader)
                if let subtitle, !subtitle.isEmpty {
                    Text(subtitle)
                        .font(.subheadline)
                        .foregroundStyle(EgressTheme.secondaryText)
                }
            }
            Spacer(minLength: 8)
            trailing
        }
        .padding(.horizontal, EgressTheme.inset)
        .padding(.top, 16)
        .padding(.bottom, 14)
    }
}

struct SectionHeading: View {
    let title: String
    var subtitle: String? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(title)
                .font(.system(size: 19, weight: .semibold, design: .rounded))
                .foregroundStyle(EgressTheme.primaryText)
                .accessibilityAddTraits(.isHeader)
            if let subtitle {
                Text(subtitle)
                    .font(.system(size: 13.5))
                    .foregroundStyle(EgressTheme.secondaryText)
            }
        }
    }
}

struct StatusPill: View {
    @Environment(\.colorScheme) private var colorScheme
    let label: String
    let symbol: String
    var tone: Color = EgressTheme.accent

    var body: some View {
        let dark = colorScheme == .dark
        let isNeutral = (tone == .secondary)
        let fgColor: Color = {
            if isNeutral { return EgressTheme.secondaryText }
            if tone == EgressTheme.accent { return EgressTheme.accentText }
            return tone
        }()
        let fillColor: Color = isNeutral
            ? EgressTheme.bentoInsetSurface
            : tone.opacity(dark ? 0.16 : 0.10)
        let strokeColor: Color = isNeutral
            ? EgressTheme.border
            : tone.opacity(dark ? 0.28 : 0.20)
        Label(label, systemImage: symbol)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(fgColor)
            .padding(.horizontal, 10)
            .padding(.vertical, 4.5)
            .background(fillColor, in: Capsule())
            .overlay {
                Capsule().strokeBorder(strokeColor, lineWidth: 0.75)
            }
    }
}

struct MetricTile: View {
    let title: String
    let value: String
    let symbol: String
    var tone: Color = EgressTheme.accent

    var body: some View {
        WorkspaceCard(inset: 20, radius: 18) {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 6) {
                    Text(title)
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(EgressTheme.secondaryText)
                    Spacer(minLength: 0)
                    Image(systemName: symbol)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(tone.opacity(0.88))
                        .accessibilityHidden(true)
                }
                Text(value)
                    .font(.system(size: 30, weight: .bold, design: .rounded).monospacedDigit())
                    .foregroundStyle(EgressTheme.primaryText)
                    .contentTransition(.numericText())
                    .animation(.easeOut(duration: 0.2), value: value)
                    .lineLimit(1)
            }
        }
        .accessibilityElement(children: .combine)
    }
}

struct AppBrandIcon: View {
    @Environment(\.colorScheme) private var colorScheme
    var size: CGFloat = 38

    private static let cachedImage: NSImage? = {
        if let url = Bundle.main.url(forResource: "AppIcon", withExtension: "png"),
           let img = NSImage(contentsOf: url) {
            return img
        }
        return nil
    }()

    var body: some View {
        let dark = colorScheme == .dark
        let shape = RoundedRectangle(cornerRadius: size * 0.24, style: .continuous)
        if let image = Self.cachedImage {
            Image(nsImage: image)
                .resizable()
                .interpolation(.high)
                .aspectRatio(contentMode: .fill)
                .frame(width: size, height: size)
                .clipShape(shape)
                .overlay {
                    shape.strokeBorder(dark ? Color.white.opacity(0.14) : Color.black.opacity(0.08), lineWidth: 0.75)
                }
                .shadow(color: Color.black.opacity(dark ? 0.24 : 0.08), radius: 3, x: 0, y: 1)
                .accessibilityHidden(true)
        } else {
            FeatureIcon(symbol: "point.3.connected.trianglepath.dotted", tone: EgressTheme.accent, size: size)
        }
    }
}

struct FeatureIcon: View {
    @Environment(\.colorScheme) private var colorScheme
    let symbol: String
    var tone: Color = EgressTheme.accent
    var size: CGFloat = 36

    var body: some View {
        let dark = colorScheme == .dark
        let shape = RoundedRectangle(cornerRadius: size * 0.26, style: .continuous)
        Image(systemName: symbol)
            .font(.system(size: size * 0.42, weight: .semibold))
            .foregroundStyle(tone)
            .frame(width: size, height: size)
            .background(tone.opacity(dark ? 0.14 : 0.10), in: shape)
            .overlay {
                shape.strokeBorder(tone.opacity(dark ? 0.24 : 0.18), lineWidth: 0.75)
            }
            .accessibilityHidden(true)
    }
}

enum WorkspaceCardStyle {
    case regular
    case clear
}

struct WorkspaceCard<Content: View>: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback

    var inset: CGFloat = 18
    var radius: CGFloat = EgressTheme.radius
    var style: WorkspaceCardStyle = .regular
    @ViewBuilder let content: Content

    var body: some View {
        let solid = reduceTransparency || forceSolidFallback
        let dark = colorScheme == .dark
        let effectiveRadius = min(radius, EgressTheme.radius)
        let shape = RoundedRectangle(cornerRadius: effectiveRadius, style: .continuous)
        let padded = content
            .padding(inset)
            .frame(maxWidth: .infinity, alignment: .leading)

        padded
            .background {
                shape
                    .fill(EgressTheme.bentoSurface)
                    .shadow(
                        color: solid ? .clear : Color.black.opacity(dark ? 0.24 : 0.04),
                        radius: solid ? 0 : 3,
                        x: 0,
                        y: solid ? 0 : 1
                    )
            }
            .overlay {
                shape.strokeBorder(EgressTheme.border, lineWidth: 1)
            }
    }
}

struct WorkspaceEmptyState<Actions: View>: View {
    let title: String
    var message: String? = nil
    let symbol: String
    @ViewBuilder let actions: Actions

    var body: some View {
        VStack(spacing: 14) {
            FeatureIcon(symbol: symbol, size: 54)
            Text(title)
                .font(.system(size: 20, weight: .semibold, design: .rounded))
                .foregroundStyle(EgressTheme.primaryText)
            if let message, !message.isEmpty {
                Text(message)
                    .font(.subheadline)
                    .foregroundStyle(EgressTheme.secondaryText)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 380)
            }
            actions
                .padding(.top, 4)
        }
        .padding(28)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

struct SearchFieldPill: View {
    let placeholder: String
    @Binding var text: String

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass")
                .foregroundStyle(EgressTheme.secondaryText)
                .accessibilityHidden(true)
            TextField(placeholder, text: $text)
                .textFieldStyle(.plain)
                .foregroundStyle(EgressTheme.primaryText)
                .accessibilityLabel(placeholder)
            if !text.isEmpty {
                Button {
                    text = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .foregroundStyle(EgressTheme.secondaryText)
                        .accessibilityLabel("清除搜索")
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 11)
        .padding(.vertical, 7)
        .glassPanel(cornerRadius: 10)
    }
}

struct LatencyBadge: View {
    @Environment(\.colorScheme) private var colorScheme
    let delay: Int?
    var action: (() -> Void)? = nil

    private var label: String {
        guard let delay else { return "测速" }
        return delay > 0 ? "\(delay) ms" : "超时"
    }

    private var color: Color {
        guard let delay else { return EgressTheme.primaryText.opacity(0.88) }
        if delay <= 0 { return .red }
        if delay < 150 { return .green }
        if delay < 400 { return .orange }
        return .red
    }

    var body: some View {
        Group {
            if let action {
                Button(action: action) { badgeContent }
                    .buttonStyle(.plain)
            } else {
                badgeContent
            }
        }
        .accessibilityLabel(delay.map { $0 > 0 ? "\($0) 毫秒" : "超时不可达" } ?? "尚未测速")
    }

    private var badgeContent: some View {
        let dark = colorScheme == .dark
        let fill: Color = delay == nil ? Color.primary.opacity(dark ? 0.14 : 0.08) : color.opacity(0.14)
        let stroke: Color = delay == nil ? (dark ? Color.white.opacity(0.20) : EgressTheme.border) : color.opacity(0.24)
        return Text(label)
            .font(.system(size: 12, weight: .semibold).monospacedDigit())
            .foregroundStyle(color)
            .padding(.horizontal, 9)
            .padding(.vertical, 4)
            .background(fill, in: Capsule())
            .overlay {
                Capsule().strokeBorder(stroke, lineWidth: 0.75)
            }
    }
}

struct GlassCluster<Content: View>: View {
    var spacing: CGFloat = 10
    @ViewBuilder let content: Content

    var body: some View {
        HStack(spacing: spacing) {
            content
        }
    }
}

/// Clean flat beUI capsule button style with subtle hover/press feedback and crisp 1px borders.
struct EgressGlassButtonStyle: ButtonStyle {
    let prominent: Bool
    var destructive: Bool = false

    func makeBody(configuration: Configuration) -> some View {
        EgressGlassButtonBody(
            configuration: configuration,
            prominent: prominent,
            destructive: destructive
        )
    }
}

private struct EgressGlassButtonBody: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.controlSize) private var controlSize
    @State private var hovered = false

    let configuration: ButtonStyleConfiguration
    let prominent: Bool
    let destructive: Bool

    private var hPad: CGFloat {
        switch controlSize {
        case .mini: return 8
        case .small: return 11
        case .large: return 16
        default: return 13
        }
    }

    private var vPad: CGFloat {
        switch controlSize {
        case .mini: return 4
        case .small: return 4.5
        case .large: return 8.5
        default: return 6.5
        }
    }

    private var labelFont: Font {
        switch controlSize {
        case .mini, .small: return .system(size: 12.5, weight: .semibold)
        case .large: return .system(size: 14, weight: .semibold)
        default: return .system(size: 13.5, weight: prominent ? .semibold : .medium)
        }
    }

    var body: some View {
        let dark = colorScheme == .dark
        let pressed = configuration.isPressed
        let fgColor: Color = prominent
            ? .white
            : (destructive ? EgressTheme.destructive : EgressTheme.primaryText)

        configuration.label
            .font(labelFont)
            .foregroundStyle(fgColor)
            .padding(.horizontal, hPad)
            .padding(.vertical, vPad)
            .background {
                buttonBackdrop(dark: dark, pressed: pressed)
            }
            .overlay {
                borderOverlay(dark: dark)
            }
            .contentShape(Capsule())
            .scaleEffect(pressed ? 0.98 : 1.0)
            .opacity(isEnabled ? 1.0 : 0.46)
            .onHover { hovered = $0 }
            .animation(.easeOut(duration: 0.12), value: pressed)
            .animation(.easeOut(duration: 0.12), value: hovered)
    }

    @ViewBuilder
    private func buttonBackdrop(dark: Bool, pressed: Bool) -> some View {
        if prominent {
            ZStack {
                Capsule().fill(hovered && !pressed ? EgressTheme.accentHover : EgressTheme.accent)
                if pressed {
                    Capsule().fill(Color.black.opacity(0.14))
                }
            }
        } else if destructive {
            Capsule().fill(
                EgressTheme.destructive.opacity(
                    pressed ? (dark ? 0.24 : 0.15) : (hovered ? (dark ? 0.19 : 0.12) : (dark ? 0.14 : 0.08))
                )
            )
        } else {
            ZStack {
                Capsule().fill(dark ? EgressTheme.bentoInsetSurface : EgressTheme.bentoSurface)
                if hovered && !pressed {
                    Capsule().fill(EgressTheme.hoverSurface)
                }
                if pressed {
                    Capsule().fill(Color.black.opacity(dark ? 0.16 : 0.06))
                }
            }
        }
    }

    @ViewBuilder
    private func borderOverlay(dark: Bool) -> some View {
        if prominent {
            EmptyView()
        } else if destructive {
            Capsule().strokeBorder(
                EgressTheme.destructive.opacity(hovered ? (dark ? 0.42 : 0.30) : (dark ? 0.30 : 0.22)),
                lineWidth: 0.75
            )
        } else {
            Capsule().strokeBorder(
                hovered ? EgressTheme.controlBorder : EgressTheme.border,
                lineWidth: 1
            )
        }
    }
}

private struct GlassControl: ViewModifier {
    @Environment(\.colorScheme) private var colorScheme
    let interactive: Bool

    func body(content: Content) -> some View {
        let dark = colorScheme == .dark
        content
            .foregroundStyle(EgressTheme.primaryText)
            .background {
                Capsule()
                    .fill(dark ? EgressTheme.bentoInsetSurface : EgressTheme.bentoSurface)
                    .shadow(color: Color.black.opacity(dark ? 0.20 : 0.04), radius: 3, x: 0, y: 1)
            }
            .overlay {
                Capsule().strokeBorder(EgressTheme.controlBorder, lineWidth: 1)
            }
    }
}

private struct GlassPanelModifier: ViewModifier {
    @Environment(\.colorScheme) private var colorScheme
    let cornerRadius: CGFloat
    let tint: Color?

    func body(content: Content) -> some View {
        let dark = colorScheme == .dark
        let shape = RoundedRectangle(cornerRadius: min(cornerRadius, EgressTheme.radius), style: .continuous)
        content
            .background {
                ZStack {
                    shape.fill(tint == nil ? EgressTheme.bentoInsetSurface : EgressTheme.bentoSurface)
                    if let tint {
                        shape.fill(tint.opacity(dark ? 0.14 : 0.09))
                    }
                }
            }
            .overlay {
                shape.strokeBorder(
                    tint?.opacity(dark ? 0.28 : 0.20) ?? EgressTheme.border,
                    lineWidth: 1
                )
            }
    }
}

private struct EgressHoverModifier: ViewModifier {
    let cornerRadius: CGFloat
    @State private var hovered = false

    func body(content: Content) -> some View {
        content
            .background {
                if hovered {
                    RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                        .fill(EgressTheme.hoverSurface)
                }
            }
            .animation(.easeOut(duration: 0.14), value: hovered)
            .onHover { hovered = $0 }
    }
}

private struct PrimaryGlassButtonModifier: ViewModifier {
    func body(content: Content) -> some View {
        content
            .buttonStyle(EgressGlassButtonStyle(prominent: true))
    }
}

private struct SecondaryGlassButtonModifier: ViewModifier {
    let destructive: Bool

    func body(content: Content) -> some View {
        content
            .buttonStyle(EgressGlassButtonStyle(prominent: false, destructive: destructive))
    }
}

/// Shared option model for non-dimming segmented and menu pickers.
struct EgressPickerOption<Value: Hashable>: Identifiable {
    let value: Value
    let title: String
    let symbol: String?
    var id: Value { value }

    init(_ title: String, value: Value, symbol: String? = nil) {
        self.title = title
        self.value = value
        self.symbol = symbol
    }
}

/// Non-dimming capsule segmented control with animated accent pill so active selection
/// stays crisp and accented even when the window is unfocused.
struct EgressSegmentedControl<SelectionValue: Hashable>: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback
    @Environment(\.egressIsOffscreenPreview) private var isOffscreenPreview
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.controlSize) private var controlSize
    @Namespace private var indicatorNamespace
    @State private var hoveredValue: SelectionValue?

    let title: String
    @Binding var selection: SelectionValue
    let options: [EgressPickerOption<SelectionValue>]

    private var verticalPadding: CGFloat {
        switch controlSize {
        case .mini: return 3
        case .small: return 4
        case .large: return 6.5
        default: return 5.5
        }
    }

    private var labelFontSize: CGFloat {
        switch controlSize {
        case .mini, .small: return 12
        case .large: return 13.5
        default: return 13
        }
    }

    var body: some View {
        let dark = colorScheme == .dark
        let solid = reduceTransparency || forceSolidFallback

        HStack(spacing: 2) {
            ForEach(options) { option in
                let selected = (selection == option.value)
                let hovered = (hoveredValue == option.value)

                Button {
                    withAnimation(.spring(response: 0.22, dampingFraction: 0.85)) {
                        selection = option.value
                    }
                } label: {
                    let segmentLabel = HStack(spacing: 5) {
                        if let symbol = option.symbol {
                            Image(systemName: symbol)
                                .font(.system(size: labelFontSize - 1, weight: selected ? .semibold : .medium))
                        }
                        Text(option.title)
                            .font(.system(size: labelFontSize, weight: selected ? .semibold : .medium))
                    }
                    .foregroundStyle(
                        selected
                            ? Color.white
                            : (hovered ? EgressTheme.primaryText : EgressTheme.primaryText.opacity(0.80))
                    )
                    .lineLimit(1)
                    .padding(.horizontal, 10)
                    .padding(.vertical, verticalPadding)
                    .frame(maxWidth: .infinity)

                    segmentLabel
                        .background {
                            if selected {
                                Capsule()
                                    .fill(EgressTheme.accent)
                                    .matchedGeometryEffect(id: "egress-segment-pill", in: indicatorNamespace)
                            } else if hovered {
                                Capsule().fill(EgressTheme.hoverSurface)
                            }
                        }
                        .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .onHover { isOver in
                    if isOver {
                        hoveredValue = option.value
                    } else if hoveredValue == option.value {
                        hoveredValue = nil
                    }
                }
                .accessibilityAddTraits(selected ? [.isButton, .isSelected] : [.isButton])
            }
        }
        .padding(3)
        .modifier(SegmentedTrackModifier(solid: solid, dark: dark, isOffscreenPreview: isOffscreenPreview))
        .opacity(isEnabled ? 1.0 : 0.48)
        .accessibilityElement(children: .contain)
        .accessibilityLabel(title)
    }
}

/// Non-dimming menu picker replacing native AppKit NSPopUpButton chrome so labels and chevrons
/// stay crisp when unfocused.
struct EgressMenuPicker<SelectionValue: Hashable>: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback
    @Environment(\.isEnabled) private var isEnabled
    @State private var hovered = false

    let title: String
    @Binding var selection: SelectionValue
    let options: [EgressPickerOption<SelectionValue>]

    private var selectedTitle: String {
        options.first(where: { $0.value == selection })?.title ?? ""
    }

    var body: some View {
        let dark = colorScheme == .dark
        let shape = RoundedRectangle(cornerRadius: 9, style: .continuous)

        Menu {
            ForEach(options) { option in
                Button {
                    selection = option.value
                } label: {
                    if option.value == selection {
                        Label(option.title, systemImage: "checkmark")
                    } else {
                        Text(option.title)
                    }
                }
            }
        } label: {
            HStack(spacing: 8) {
                Text(selectedTitle)
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(EgressTheme.primaryText)
                    .lineLimit(1)
                Spacer(minLength: 4)
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(EgressTheme.secondaryText)
                    .accessibilityHidden(true)
            }
            .padding(.horizontal, 11)
            .padding(.vertical, 6)
            .frame(maxWidth: .infinity)
            .background {
                ZStack {
                    shape.fill(dark ? EgressTheme.bentoInsetSurface : EgressTheme.bentoSurface)
                    if hovered {
                        shape.fill(EgressTheme.hoverSurface)
                    }
                }
            }
            .overlay {
                shape.strokeBorder(
                    hovered ? EgressTheme.controlBorder : EgressTheme.border,
                    lineWidth: 1
                )
            }
            .contentShape(shape)
        }
        .menuStyle(.button)
        .buttonStyle(.plain)
        .menuIndicator(.hidden)
        .opacity(isEnabled ? 1.0 : 0.48)
        .onHover { hovered = $0 }
        .animation(.easeOut(duration: 0.12), value: hovered)
        .accessibilityLabel(title)
        .accessibilityValue(selectedTitle)
    }
}

/// Non-dimming switch toggle style that keeps its vibrant accent fill even when unfocused.
struct EgressSwitchToggleStyle: ToggleStyle {
    var tint: Color = EgressTheme.accent
    var showsLabel: Bool = true

    func makeBody(configuration: Configuration) -> some View {
        if showsLabel {
            HStack(spacing: 12) {
                configuration.label
                Spacer(minLength: 8)
                EgressSwitchControl(isOn: configuration.$isOn, tint: tint)
            }
        } else {
            EgressSwitchControl(isOn: configuration.$isOn, tint: tint)
        }
    }
}

private struct EgressSwitchControl: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback
    @Environment(\.isEnabled) private var isEnabled
    @State private var hovered = false

    @Binding var isOn: Bool
    let tint: Color

    var body: some View {
        let dark = colorScheme == .dark
        let solid = reduceTransparency || forceSolidFallback

        Button {
            withAnimation(.spring(response: 0.22, dampingFraction: 0.82)) {
                isOn.toggle()
            }
        } label: {
            ZStack(alignment: isOn ? .trailing : .leading) {
                Capsule()
                    .fill(trackFill(dark: dark, solid: solid))
                    .overlay {
                        if hovered {
                            Capsule().fill(Color.white.opacity(isOn ? 0.09 : (dark ? 0.07 : 0.06)))
                        }
                    }
                    .overlay {
                        Capsule().strokeBorder(
                            isOn
                                ? Color.white.opacity(dark ? 0.22 : 0.28)
                                : (dark ? Color.white.opacity(0.14) : Color(.sRGB, red: 0.08, green: 0.14, blue: 0.24, opacity: 0.14)),
                            lineWidth: 0.75
                        )
                    }
                    .frame(width: 38, height: 22)

                Circle()
                    .fill(Color.white)
                    .frame(width: 18, height: 18)
                    .shadow(color: Color.black.opacity(dark ? 0.35 : 0.22), radius: 2.5, x: 0, y: 1)
                    .padding(2)
            }
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .opacity(isEnabled ? 1.0 : 0.45)
        .onHover { hovered = $0 }
        .animation(.spring(response: 0.22, dampingFraction: 0.82), value: isOn)
        .animation(.easeOut(duration: 0.12), value: hovered)
        .accessibilityValue(isOn ? "开" : "关")
    }

    private func trackFill(dark: Bool, solid: Bool) -> AnyShapeStyle {
        if isOn {
            return AnyShapeStyle(tint)
        }
        return AnyShapeStyle(
            dark
                ? Color.white.opacity(0.16)
                : Color(.sRGB, red: 0.059, green: 0.090, blue: 0.165, opacity: 0.16)
        )
    }
}

extension ToggleStyle where Self == EgressSwitchToggleStyle {
    static var egressSwitch: EgressSwitchToggleStyle { EgressSwitchToggleStyle() }

    static func egressSwitch(
        tint: Color = EgressTheme.accent,
        showsLabel: Bool = true
    ) -> EgressSwitchToggleStyle {
        EgressSwitchToggleStyle(tint: tint, showsLabel: showsLabel)
    }
}

/// Non-dimming linear progress bar style preserving native ProgressView semantics & accessibility.
struct EgressLinearProgressViewStyle: ProgressViewStyle {
    var tint: Color = EgressTheme.accent
    var height: CGFloat = 6

    func makeBody(configuration: Configuration) -> some View {
        EgressLinearProgressBody(
            configuration: configuration,
            tint: tint,
            height: height
        )
    }
}

private struct EgressLinearProgressBody: View {
    @Environment(\.colorScheme) private var colorScheme
    let configuration: ProgressViewStyleConfiguration
    let tint: Color
    let height: CGFloat

    var body: some View {
        let dark = colorScheme == .dark
        let fraction = min(1.0, max(0.0, configuration.fractionCompleted ?? 0))

        VStack(alignment: .leading, spacing: 7) {
            configuration.label
            GeometryReader { geo in
                ZStack(alignment: .leading) {
                    Capsule()
                        .fill(
                            dark
                                ? Color.white.opacity(0.14)
                                : Color(.sRGB, red: 0.08, green: 0.14, blue: 0.24, opacity: 0.11)
                        )
                    if fraction > 0 {
                        Capsule()
                            .fill(tint)
                            .frame(width: min(geo.size.width, max(height, geo.size.width * fraction)))
                    }
                }
            }
            .frame(height: height)
        }
    }
}

extension ProgressViewStyle where Self == EgressLinearProgressViewStyle {
    static var egressLinear: EgressLinearProgressViewStyle { EgressLinearProgressViewStyle() }

    static func egressLinear(
        tint: Color = EgressTheme.accent,
        height: CGFloat = 6
    ) -> EgressLinearProgressViewStyle {
        EgressLinearProgressViewStyle(tint: tint, height: height)
    }
}

extension View {
    func bentoCard(cornerRadius: CGFloat = 18) -> some View {
        modifier(BentoCardModifier(cornerRadius: cornerRadius))
    }

    func glassControl(interactive: Bool = true) -> some View {
        modifier(GlassControl(interactive: interactive))
    }

    func glassPanel(cornerRadius: CGFloat = 18, tint: Color? = nil) -> some View {
        modifier(GlassPanelModifier(cornerRadius: cornerRadius, tint: tint))
    }

    func egressHover(cornerRadius: CGFloat = 10) -> some View {
        modifier(EgressHoverModifier(cornerRadius: cornerRadius))
    }

    func primaryGlassButton() -> some View {
        modifier(PrimaryGlassButtonModifier())
    }

    func secondaryGlassButton(destructive: Bool = false) -> some View {
        modifier(SecondaryGlassButtonModifier(destructive: destructive))
    }

    @ViewBuilder
    func egressScrollEdgeEffect() -> some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            scrollEdgeEffectStyle(.soft, for: .top)
        } else {
            self
        }
        #else
        self
        #endif
    }

    @ViewBuilder
    func egressHiddenToolbarBackground() -> some View {
        if #available(macOS 15.0, *) {
            toolbarBackgroundVisibility(.hidden, for: .windowToolbar)
        } else {
            self
        }
    }
}

enum ProfileSource: String, CaseIterable, Identifiable {
    case subscription
    case localYAML

    var id: Self { self }
    var title: String { self == .subscription ? "订阅链接" : "本地 YAML" }
    var symbol: String { self == .subscription ? "link" : "doc.text" }
}

private struct SegmentedTrackModifier: ViewModifier {
    let solid: Bool
    let dark: Bool
    let isOffscreenPreview: Bool

    func body(content: Content) -> some View {
        content
            .background {
                Capsule().fill(EgressTheme.bentoInsetSurface)
            }
            .overlay {
                Capsule().strokeBorder(EgressTheme.border, lineWidth: 1)
            }
    }
}

private struct BentoCardModifier: ViewModifier {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.egressForceSolidFallback) private var forceSolidFallback
    let cornerRadius: CGFloat

    func body(content: Content) -> some View {
        let dark = colorScheme == .dark
        let solid = reduceTransparency || forceSolidFallback
        let shape = RoundedRectangle(cornerRadius: min(cornerRadius, EgressTheme.radius), style: .continuous)
        content
            .background {
                shape
                    .fill(EgressTheme.bentoSurface)
                    .shadow(
                        color: solid ? .clear : Color.black.opacity(dark ? 0.24 : 0.04),
                        radius: solid ? 0 : 3,
                        x: 0,
                        y: solid ? 0 : 1
                    )
            }
            .overlay {
                shape.strokeBorder(EgressTheme.border, lineWidth: 1)
            }
    }
}

struct ScallopedSealShape: Shape {
    var lobes: Int = 12
    var depth: CGFloat = 0.055

    func path(in rect: CGRect) -> Path {
        let center = CGPoint(x: rect.midX, y: rect.midY)
        let baseRadius = min(rect.width, rect.height) * 0.5 * (1 - depth)
        let amplitude = min(rect.width, rect.height) * 0.5 * depth
        let steps = lobes * 16
        var path = Path()
        for i in 0...steps {
            let angle = (Double(i) / Double(steps)) * .pi * 2.0
            let wave = cos(angle * Double(lobes))
            let r = baseRadius + amplitude * CGFloat(wave)
            let pt = CGPoint(x: center.x + r * CGFloat(cos(angle)), y: center.y + r * CGFloat(sin(angle)))
            if i == 0 {
                path.move(to: pt)
            } else {
                path.addLine(to: pt)
            }
        }
        path.closeSubpath()
        return path
    }
}

struct LiquidGlassPowerButton: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @State private var hovered = false

    let isRunning: Bool
    let action: () -> Void

    var body: some View {
        let dark = colorScheme == .dark

        Button(action: action) {
            ZStack {
                Circle()
                    .fill(
                        isRunning
                            ? EgressTheme.accent.opacity(dark ? 0.18 : 0.13)
                            : Color.clear
                    )
                    .frame(width: 68, height: 68)

                Circle()
                    .fill(
                        isRunning
                            ? (hovered ? EgressTheme.accentHover : EgressTheme.accent)
                            : EgressTheme.bentoInsetSurface
                    )
                    .overlay {
                        if !isRunning {
                            Circle().strokeBorder(
                                hovered ? EgressTheme.controlBorder : EgressTheme.border,
                                lineWidth: 1
                            )
                        }
                    }
                    .frame(width: 56, height: 56)

                Image(systemName: "power")
                    .font(.system(size: 21, weight: .semibold))
                    .foregroundStyle(isRunning ? Color.white : EgressTheme.secondaryText)
            }
            .frame(width: 72, height: 72)
            .contentShape(Circle())
            .scaleEffect(hovered ? 1.03 : 1.0)
            .animation(.spring(response: 0.22, dampingFraction: 0.82), value: hovered)
            .animation(.spring(response: 0.24, dampingFraction: 0.84), value: isRunning)
        }
        .buttonStyle(.plain)
        .onHover { hovered = $0 }
        .opacity(isEnabled ? 1.0 : 0.5)
        .accessibilityLabel(isRunning ? "停止核心" : "启动核心")
    }
}

enum EgressFormat {
    static func flagEmoji(for countryCode: String) -> String {
        let code = countryCode.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
        guard code.count == 2 else { return "🌐" }
        var scalars = String.UnicodeScalarView()
        for scalar in code.unicodeScalars {
            guard scalar.value >= 65 && scalar.value <= 90,
                  let regional = UnicodeScalar(127397 + scalar.value) else {
                return "🌐"
            }
            scalars.append(regional)
        }
        return String(scalars)
    }

    static func duration(from start: Date?, to now: Date = Date()) -> String {
        guard let start else { return "00:00:00" }
        let total = max(0, Int(now.timeIntervalSince(start)))
        let h = total / 3600
        let m = (total % 3600) / 60
        let s = total % 60
        return String(format: "%02d:%02d:%02d", h, m, s)
    }

    static func compactDuration(seconds: Int) -> String {
        let s = max(0, seconds)
        if s < 60 { return "\(s)s" }
        if s < 3600 { return "\(s / 60)m" }
        if s < 86400 { return "\(s / 3600)h" }
        return "\(s / 86400)d"
    }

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

    static func connectionAge(startISO: String, now: Date = Date()) -> String {
        guard !startISO.isEmpty,
              let date = isoFractional.date(from: startISO) ?? isoStandard.date(from: startISO) else {
            return "-"
        }
        return compactDuration(seconds: Int(now.timeIntervalSince(date)))
    }

    static func relativeUpdate(from date: Date, now: Date = Date()) -> String {
        let diff = max(0, Int(now.timeIntervalSince(date)))
        if diff < 60 { return "刚刚更新" }
        if diff < 3600 { return "更新于 \(diff / 60) 分钟前" }
        if diff < 86400 { return "更新于 \(diff / 3600) 小时前" }
        return "更新于 \(diff / 86400) 天前"
    }

    static func remainingDays(expire: Int64, now: Date = Date()) -> String? {
        guard expire > 0 else { return nil }
        let expDate = Date(timeIntervalSince1970: TimeInterval(expire))
        let days = Int(ceil(expDate.timeIntervalSince(now) / 86400.0))
        if days <= 0 { return "已到期" }
        return "剩余 \(days) 天"
    }

    static func rateParts(_ bytesPerSec: Int64) -> (value: String, unit: String) {
        let val = Double(max(0, bytesPerSec))
        let units = ["B/s", "KB/s", "MB/s", "GB/s"]
        var size = val
        var idx = 0
        while size >= 1024 && idx < units.count - 1 {
            size /= 1024
            idx += 1
        }
        if idx == 0 {
            return ("\(Int64(size))", units[idx])
        }
        return (String(format: "%.1f", size), units[idx])
    }

    static func bytesParts(_ count: Int64) -> (value: String, unit: String) {
        let val = Double(max(0, count))
        let units = ["B", "KB", "MB", "GB", "TB"]
        var size = val
        var idx = 0
        while size >= 1024 && idx < units.count - 1 {
            size /= 1024
            idx += 1
        }
        if idx == 0 {
            return ("\(Int64(size))", units[idx])
        }
        return (String(format: "%.1f", size), units[idx])
    }
}
