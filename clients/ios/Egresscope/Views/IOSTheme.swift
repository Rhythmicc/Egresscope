import SwiftUI

enum IOSTheme {
    static let accent = Color(red: 0.145, green: 0.490, blue: 0.961)
    static let green = Color(red: 0.125, green: 0.729, blue: 0.439)
    static let orange = Color(red: 0.945, green: 0.569, blue: 0.141)
    static let red = Color(red: 0.902, green: 0.255, blue: 0.294)

    static let cardBackground = Color(uiColor: .secondarySystemGroupedBackground)
    static let pageBackground = Color(uiColor: .systemGroupedBackground)
    static let subtleFill = Color(uiColor: .tertiarySystemFill)
}

struct IOSCard<Content: View>: View {
    var padding: CGFloat = 14
    @ViewBuilder let content: Content

    var body: some View {
        content
            .padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(IOSTheme.cardBackground, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
    }
}

struct StatusPill: View {
    let text: String
    let tint: Color

    var body: some View {
        Text(text)
            .font(.caption2.weight(.semibold))
            .foregroundStyle(tint)
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(tint.opacity(0.14), in: Capsule())
    }
}

struct DelayBadge: View {
    let ms: Int?

    var body: some View {
        if let ms, ms > 0, ms < 65535 {
            let color: Color = ms < 220 ? IOSTheme.green : (ms < 500 ? IOSTheme.orange : IOSTheme.red)
            Text("\(ms) ms")
                .font(.caption2.weight(.semibold).monospacedDigit())
                .foregroundStyle(color)
                .padding(.horizontal, 7)
                .padding(.vertical, 3)
                .background(color.opacity(0.14), in: Capsule())
        } else {
            Text("—")
                .font(.caption2.monospacedDigit())
                .foregroundStyle(.secondary)
                .padding(.horizontal, 7)
                .padding(.vertical, 3)
                .background(IOSTheme.subtleFill, in: Capsule())
        }
    }
}
