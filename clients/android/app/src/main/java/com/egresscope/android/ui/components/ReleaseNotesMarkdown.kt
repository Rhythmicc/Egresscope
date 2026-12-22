package com.egresscope.android.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.ui.theme.BeUiColors
import com.egresscope.android.ui.theme.LocalBeColors

sealed interface ReleaseNoteBlock {
    data class Heading(val level: Int, val text: String) : ReleaseNoteBlock
    data class Bullet(val marker: String, val text: String, val indentLevel: Int = 0) : ReleaseNoteBlock
    data class Paragraph(val text: String) : ReleaseNoteBlock
    data class CodeBlock(val code: String) : ReleaseNoteBlock
    data object Divider : ReleaseNoteBlock
}

sealed interface InlineToken {
    data class Plain(val text: String) : InlineToken
    data class Bold(val text: String) : InlineToken
    data class Code(val text: String) : InlineToken
    data class Link(val label: String, val url: String) : InlineToken
}

private val HTML_COMMENT_REGEX = Regex("<!--[\\s\\S]*?-->")
private val HEADING_REGEX = Regex("^(#{1,6})\\s+(.+?)\\s*#*$")
private val HORIZONTAL_RULE_REGEX = Regex("^([-*_])\\1{2,}$")
private val UNORDERED_BULLET_REGEX = Regex("^(\\s*)[-*•]\\s+(.+)$")
private val ORDERED_BULLET_REGEX = Regex("^(\\s*)(\\d+)\\.\\s+(.+)$")

fun parseReleaseNotesBlocks(markdown: String): List<ReleaseNoteBlock> {
    val cleaned = markdown
        .replace("\r\n", "\n")
        .replace('\r', '\n')
        .replace(HTML_COMMENT_REGEX, "")
    val lines = cleaned.split('\n')
    val blocks = mutableListOf<ReleaseNoteBlock>()

    var i = 0
    while (i < lines.size) {
        val rawLine = lines[i]
        val trimmed = rawLine.trim()
        if (trimmed.isEmpty()) {
            i++
            continue
        }

        if (trimmed.startsWith("```")) {
            val codeLines = mutableListOf<String>()
            i++
            while (i < lines.size && !lines[i].trim().startsWith("```")) {
                codeLines.add(lines[i])
                i++
            }
            if (i < lines.size) {
                i++ // consume closing fence
            }
            val code = codeLines.joinToString("\n").trimEnd()
            if (code.isNotBlank()) {
                blocks.add(ReleaseNoteBlock.CodeBlock(code))
            }
            continue
        }

        if (HORIZONTAL_RULE_REGEX.matches(trimmed)) {
            blocks.add(ReleaseNoteBlock.Divider)
            i++
            continue
        }

        val headingMatch = HEADING_REGEX.matchEntire(trimmed)
        if (headingMatch != null) {
            val level = headingMatch.groupValues[1].length.coerceIn(1, 4)
            val text = headingMatch.groupValues[2].trim()
            if (text.isNotEmpty()) {
                blocks.add(ReleaseNoteBlock.Heading(level = level, text = text))
            }
            i++
            continue
        }

        val unorderedMatch = UNORDERED_BULLET_REGEX.matchEntire(rawLine)
        val orderedMatch = if (unorderedMatch == null) ORDERED_BULLET_REGEX.matchEntire(rawLine) else null
        if (unorderedMatch != null || orderedMatch != null) {
            val indentSpaces: Int
            val marker: String
            val textBuilder = StringBuilder()
            if (unorderedMatch != null) {
                indentSpaces = unorderedMatch.groupValues[1].length
                marker = "•"
                textBuilder.append(unorderedMatch.groupValues[2].trim())
            } else {
                indentSpaces = orderedMatch!!.groupValues[1].length
                marker = "${orderedMatch.groupValues[2]}."
                textBuilder.append(orderedMatch.groupValues[3].trim())
            }
            i++
            while (i < lines.size) {
                val nextRaw = lines[i]
                val nextTrimmed = nextRaw.trim()
                if (nextTrimmed.isEmpty() || isBlockStarter(nextRaw, nextTrimmed)) {
                    break
                }
                textBuilder.append(' ').append(nextTrimmed)
                i++
            }
            blocks.add(
                ReleaseNoteBlock.Bullet(
                    marker = marker,
                    text = textBuilder.toString(),
                    indentLevel = (indentSpaces / 2).coerceIn(0, 2),
                ),
            )
            continue
        }

        val paraBuilder = StringBuilder(trimmed)
        i++
        while (i < lines.size) {
            val nextRaw = lines[i]
            val nextTrimmed = nextRaw.trim()
            if (nextTrimmed.isEmpty() || isBlockStarter(nextRaw, nextTrimmed)) {
                break
            }
            paraBuilder.append(' ').append(nextTrimmed)
            i++
        }
        blocks.add(ReleaseNoteBlock.Paragraph(paraBuilder.toString()))
    }

    return blocks
}

private fun isBlockStarter(rawLine: String, trimmed: String): Boolean {
    return trimmed.startsWith("```") ||
        HORIZONTAL_RULE_REGEX.matches(trimmed) ||
        HEADING_REGEX.matches(trimmed) ||
        UNORDERED_BULLET_REGEX.matches(rawLine) ||
        ORDERED_BULLET_REGEX.matches(rawLine)
}

fun parseInlineTokens(text: String): List<InlineToken> {
    if (text.isEmpty()) return emptyList()
    val tokens = mutableListOf<InlineToken>()
    val plainBuf = StringBuilder()

    fun flushPlain() {
        if (plainBuf.isNotEmpty()) {
            tokens.add(InlineToken.Plain(plainBuf.toString()))
            plainBuf.setLength(0)
        }
    }

    var i = 0
    val n = text.length
    while (i < n) {
        val ch = text[i]

        // Inline code: `...`
        if (ch == '`') {
            val end = text.indexOf('`', startIndex = i + 1)
            if (end > i + 1) {
                flushPlain()
                tokens.add(InlineToken.Code(text.substring(i + 1, end)))
                i = end + 1
                continue
            }
        }

        // Bold: **...** or __...__
        if ((ch == '*' && i + 1 < n && text[i + 1] == '*') ||
            (ch == '_' && i + 1 < n && text[i + 1] == '_')
        ) {
            val delim = if (ch == '*') "**" else "__"
            val end = text.indexOf(delim, startIndex = i + 2)
            if (end > i + 2) {
                flushPlain()
                val inner = text.substring(i + 2, end)
                // Preserve nested inline code inside bold segments cleanly by stripping backticks inside bold.
                val subTokens = parseInlineTokens(inner)
                if (subTokens.all { it is InlineToken.Plain }) {
                    tokens.add(InlineToken.Bold(inner))
                } else {
                    subTokens.forEach { sub ->
                        when (sub) {
                            is InlineToken.Plain -> tokens.add(InlineToken.Bold(sub.text))
                            else -> tokens.add(sub)
                        }
                    }
                }
                i = end + 2
                continue
            }
        }

        // Markdown link: [label](url)
        if (ch == '[') {
            val closeBracket = text.indexOf(']', startIndex = i + 1)
            if (closeBracket > i + 1 && closeBracket + 1 < n && text[closeBracket + 1] == '(') {
                val closeParen = text.indexOf(')', startIndex = closeBracket + 2)
                if (closeParen > closeBracket + 2) {
                    val label = text.substring(i + 1, closeBracket)
                    val url = text.substring(closeBracket + 2, closeParen).trim()
                    if (label.isNotBlank() && url.isNotBlank()) {
                        flushPlain()
                        tokens.add(InlineToken.Link(label = label, url = url))
                        i = closeParen + 1
                        continue
                    }
                }
            }
        }

        plainBuf.append(ch)
        i++
    }

    flushPlain()
    return tokens
}

private fun buildInlineAnnotatedString(
    text: String,
    colors: BeUiColors,
    compact: Boolean,
): AnnotatedString {
    val tokens = parseInlineTokens(text)
    val codeFontSize = if (compact) 10.5.sp else 11.sp
    return buildAnnotatedString {
        tokens.forEach { token ->
            when (token) {
                is InlineToken.Plain -> append(token.text)
                is InlineToken.Bold -> withStyle(
                    SpanStyle(
                        fontWeight = FontWeight.SemiBold,
                        color = colors.primaryText,
                    ),
                ) {
                    append(token.text)
                }
                is InlineToken.Code -> withStyle(
                    SpanStyle(
                        fontFamily = FontFamily.Monospace,
                        fontSize = codeFontSize,
                        background = colors.surfaceInset,
                        color = colors.primaryText,
                    ),
                ) {
                    append(" ${token.text} ")
                }
                is InlineToken.Link -> withStyle(
                    SpanStyle(
                        color = colors.accent,
                        fontWeight = FontWeight.Medium,
                    ),
                ) {
                    append(token.label)
                }
            }
        }
    }
}

@Composable
fun ReleaseNotesMarkdown(
    markdown: String,
    modifier: Modifier = Modifier,
    maxBlocks: Int? = null,
    compact: Boolean = false,
) {
    val c = LocalBeColors.current
    val allBlocks = remember(markdown) { parseReleaseNotesBlocks(markdown) }
    val visibleBlocks = if (maxBlocks != null && allBlocks.size > maxBlocks) {
        allBlocks.take(maxBlocks)
    } else {
        allBlocks
    }
    val truncated = maxBlocks != null && allBlocks.size > maxBlocks

    val bodyFontSize = if (compact) 11.5.sp else 12.5.sp
    val bodyLineHeight = if (compact) 16.sp else 18.sp
    val bodyColor = if (compact) c.secondaryText else c.primaryText
    val itemSpacing = if (compact) 4.dp else 6.dp

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(itemSpacing),
    ) {
        visibleBlocks.forEachIndexed { idx, block ->
            when (block) {
                is ReleaseNoteBlock.Heading -> {
                    if (idx > 0) {
                        Spacer(Modifier.height(if (compact) 2.dp else 4.dp))
                    }
                    val headingSize = when {
                        compact -> if (block.level <= 2) 12.sp else 11.5.sp
                        block.level <= 2 -> 13.5.sp
                        else -> 12.5.sp
                    }
                    val headingColor = if (block.level >= 3) c.accent else c.primaryText
                    Text(
                        text = buildInlineAnnotatedString(block.text, c, compact),
                        color = headingColor,
                        fontSize = headingSize,
                        fontWeight = FontWeight.SemiBold,
                        lineHeight = if (compact) 16.sp else 18.sp,
                        maxLines = if (compact) 1 else Int.MAX_VALUE,
                        overflow = TextOverflow.Ellipsis,
                    )
                }

                is ReleaseNoteBlock.Bullet -> {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(start = (block.indentLevel * 10).dp),
                        verticalAlignment = Alignment.Top,
                    ) {
                        Text(
                            text = block.marker,
                            color = c.accent,
                            fontSize = bodyFontSize,
                            fontWeight = FontWeight.Bold,
                            lineHeight = bodyLineHeight,
                        )
                        Spacer(Modifier.width(6.dp))
                        Text(
                            text = buildInlineAnnotatedString(block.text, c, compact),
                            color = bodyColor,
                            fontSize = bodyFontSize,
                            lineHeight = bodyLineHeight,
                            modifier = Modifier.weight(1f),
                            maxLines = if (compact) 2 else Int.MAX_VALUE,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }

                is ReleaseNoteBlock.Paragraph -> {
                    Text(
                        text = buildInlineAnnotatedString(block.text, c, compact),
                        color = bodyColor,
                        fontSize = bodyFontSize,
                        lineHeight = bodyLineHeight,
                        maxLines = if (compact) 2 else Int.MAX_VALUE,
                        overflow = TextOverflow.Ellipsis,
                    )
                }

                is ReleaseNoteBlock.CodeBlock -> {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(7.dp))
                            .background(c.surfaceInset)
                            .border(1.dp, c.border, RoundedCornerShape(7.dp))
                            .padding(horizontal = 8.dp, vertical = 6.dp),
                    ) {
                        Text(
                            text = block.code,
                            color = c.primaryText,
                            fontFamily = FontFamily.Monospace,
                            fontSize = 11.sp,
                            lineHeight = 15.sp,
                            maxLines = if (compact) 3 else Int.MAX_VALUE,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }

                ReleaseNoteBlock.Divider -> {
                    HorizontalDivider(color = c.divider, thickness = 1.dp)
                }
            }
        }

        if (truncated) {
            Text(
                text = "点击「发布页」查看完整更新日志",
                color = c.secondaryText,
                fontSize = 11.sp,
            )
        }
    }
}
