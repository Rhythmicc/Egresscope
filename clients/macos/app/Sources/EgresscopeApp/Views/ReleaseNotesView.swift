import SwiftUI

enum ReleaseNoteBlock: Equatable {
    case heading(level: Int, text: String)
    case bullet(marker: String, text: String, indent: Int)
    case paragraph(String)
    case codeBlock(String)
    case divider
}

enum ReleaseNotesParser {
    static func parse(_ markdown: String) -> [ReleaseNoteBlock] {
        var cleaned = markdown
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        if let commentRegex = try? NSRegularExpression(pattern: "<!--[\\s\\S]*?-->") {
            let range = NSRange(cleaned.startIndex..<cleaned.endIndex, in: cleaned)
            cleaned = commentRegex.stringByReplacingMatches(in: cleaned, range: range, withTemplate: "")
        }

        let lines = cleaned.components(separatedBy: "\n")
        var blocks: [ReleaseNoteBlock] = []
        var i = 0

        while i < lines.count {
            let rawLine = lines[i]
            let trimmed = rawLine.trimmingCharacters(in: .whitespaces)
            if trimmed.isEmpty {
                i += 1
                continue
            }

            if trimmed.hasPrefix("```") {
                var codeLines: [String] = []
                i += 1
                while i < lines.count && !lines[i].trimmingCharacters(in: .whitespaces).hasPrefix("```") {
                    codeLines.append(lines[i])
                    i += 1
                }
                if i < lines.count { i += 1 }
                let code = codeLines.joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
                if !code.isEmpty {
                    blocks.append(.codeBlock(code))
                }
                continue
            }

            if isHorizontalRule(trimmed) {
                blocks.append(.divider)
                i += 1
                continue
            }

            if let heading = parseHeading(trimmed) {
                blocks.append(heading)
                i += 1
                continue
            }

            if let bullet = parseBulletStart(rawLine) {
                var text = bullet.text
                i += 1
                while i < lines.count {
                    let nextRaw = lines[i]
                    let nextTrimmed = nextRaw.trimmingCharacters(in: .whitespaces)
                    if nextTrimmed.isEmpty || isBlockStarter(rawLine: nextRaw, trimmed: nextTrimmed) {
                        break
                    }
                    text += " " + nextTrimmed
                    i += 1
                }
                blocks.append(.bullet(marker: bullet.marker, text: text, indent: bullet.indent))
                continue
            }

            var para = trimmed
            i += 1
            while i < lines.count {
                let nextRaw = lines[i]
                let nextTrimmed = nextRaw.trimmingCharacters(in: .whitespaces)
                if nextTrimmed.isEmpty || isBlockStarter(rawLine: nextRaw, trimmed: nextTrimmed) {
                    break
                }
                para += " " + nextTrimmed
                i += 1
            }
            blocks.append(.paragraph(para))
        }

        return blocks
    }

    private static func isHorizontalRule(_ trimmed: String) -> Bool {
        guard trimmed.count >= 3 else { return false }
        let chars = Set(trimmed)
        guard chars.count == 1, let first = chars.first else { return false }
        return first == "-" || first == "*" || first == "_"
    }

    private static func parseHeading(_ trimmed: String) -> ReleaseNoteBlock? {
        guard trimmed.hasPrefix("#") else { return nil }
        let hashes = trimmed.prefix(while: { $0 == "#" })
        guard hashes.count >= 1, hashes.count <= 6 else { return nil }
        let afterHashes = trimmed.dropFirst(hashes.count)
        guard afterHashes.first == " " || afterHashes.first == "\t" else { return nil }
        var text = afterHashes.trimmingCharacters(in: .whitespaces)
        while text.hasSuffix("#") {
            text.removeLast()
        }
        text = text.trimmingCharacters(in: .whitespaces)
        guard !text.isEmpty else { return nil }
        return .heading(level: min(hashes.count, 4), text: text)
    }

    private static func parseBulletStart(_ rawLine: String) -> (marker: String, text: String, indent: Int)? {
        let leadingSpaces = rawLine.prefix(while: { $0 == " " || $0 == "\t" })
        let indentSpaces = leadingSpaces.reduce(0) { $0 + ($1 == "\t" ? 2 : 1) }
        let rest = rawLine.dropFirst(leadingSpaces.count)

        if let first = rest.first, first == "-" || first == "*" || first == "•" {
            let after = rest.dropFirst()
            if after.first == " " || after.first == "\t" {
                let content = after.trimmingCharacters(in: .whitespaces)
                if !content.isEmpty {
                    return ("•", content, min(indentSpaces / 2, 2))
                }
            }
        }

        let digits = rest.prefix(while: \.isNumber)
        if !digits.isEmpty {
            let afterDigits = rest.dropFirst(digits.count)
            if afterDigits.hasPrefix(". ") || afterDigits.hasPrefix(".\t") {
                let content = afterDigits.dropFirst(2).trimmingCharacters(in: .whitespaces)
                if !content.isEmpty {
                    return ("\(digits).", content, min(indentSpaces / 2, 2))
                }
            }
        }

        return nil
    }

    private static func isBlockStarter(rawLine: String, trimmed: String) -> Bool {
        trimmed.hasPrefix("```")
            || isHorizontalRule(trimmed)
            || parseHeading(trimmed) != nil
            || parseBulletStart(rawLine) != nil
    }
}

struct ReleaseNotesView: View {
    let markdown: String
    var maxBlocks: Int? = nil

    private var blocks: [ReleaseNoteBlock] {
        let parsed = ReleaseNotesParser.parse(markdown)
        if let maxBlocks, parsed.count > maxBlocks {
            return Array(parsed.prefix(maxBlocks))
        }
        return parsed
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(Array(blocks.enumerated()), id: \.offset) { idx, block in
                switch block {
                case .heading(let level, let text):
                    inlineMarkdownText(text)
                        .font(.system(size: level <= 2 ? 13.5 : 12.5, weight: .semibold))
                        .foregroundStyle(level >= 3 ? EgressTheme.accentText : EgressTheme.primaryText)
                        .padding(.top, idx > 0 ? 4 : 0)

                case .bullet(let marker, let text, let indent):
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Text(marker)
                            .font(.system(size: 12.5, weight: .bold))
                            .foregroundStyle(EgressTheme.accentText)
                        inlineMarkdownText(text)
                            .font(.system(size: 12.5))
                            .foregroundStyle(EgressTheme.primaryText)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .padding(.leading, CGFloat(indent) * 12)

                case .paragraph(let text):
                    inlineMarkdownText(text)
                        .font(.system(size: 12.5))
                        .foregroundStyle(EgressTheme.secondaryText)
                        .fixedSize(horizontal: false, vertical: true)

                case .codeBlock(let code):
                    Text(code)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(EgressTheme.primaryText)
                        .padding(8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(EgressTheme.surface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        .overlay {
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .strokeBorder(EgressTheme.border, lineWidth: 1)
                        }

                case .divider:
                    Rectangle()
                        .fill(EgressTheme.divider)
                        .frame(height: 1)
                        .padding(.vertical, 2)
                }
            }
        }
        .textSelection(.enabled)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func inlineMarkdownText(_ raw: String) -> Text {
        if let attr = try? AttributedString(
            markdown: raw,
            options: AttributedString.MarkdownParsingOptions(
                interpretedSyntax: .inlineOnlyPreservingWhitespace
            )
        ) {
            return Text(attr)
        }
        return Text(raw)
    }
}
