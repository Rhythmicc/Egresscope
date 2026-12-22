package com.egresscope.android

import com.egresscope.android.ui.components.InlineToken
import com.egresscope.android.ui.components.ReleaseNoteBlock
import com.egresscope.android.ui.components.parseInlineTokens
import com.egresscope.android.ui.components.parseReleaseNotesBlocks
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ReleaseNotesMarkdownTest {

    @Test
    fun parsesHeadingsBulletsCodeAndCommentsCleanly() {
        val md = """
            <!-- internal comment -->
            ## 更新亮点

            ### Android 与核心优化
            - **修复国内分流**：将 `国内媒体` 与抖音 CDN 默认直连。
            * 支持 [GitHub Releases](https://github.com/Rhythmicc/Egresscope/releases) 自动检测
              并美化更新日志展示。
            1. 补齐完整 V1+V2+V3 签名兼容。

            ---

            ```bash
            apksigner verify app.apk
            ```
        """.trimIndent()

        val blocks = parseReleaseNotesBlocks(md)
        assertEquals(7, blocks.size)

        assertEquals(ReleaseNoteBlock.Heading(2, "更新亮点"), blocks[0])
        assertEquals(ReleaseNoteBlock.Heading(3, "Android 与核心优化"), blocks[1])

        val bullet1 = blocks[2] as ReleaseNoteBlock.Bullet
        assertEquals("•", bullet1.marker)
        assertTrue(bullet1.text.contains("**修复国内分流**"))

        val bullet2 = blocks[3] as ReleaseNoteBlock.Bullet
        assertEquals("•", bullet2.marker)
        assertTrue(bullet2.text.contains("并美化更新日志展示。"))

        val ordered = blocks[4] as ReleaseNoteBlock.Bullet
        assertEquals("1.", ordered.marker)
        assertEquals("补齐完整 V1+V2+V3 签名兼容。", ordered.text)

        assertEquals(ReleaseNoteBlock.Divider, blocks[5])
        assertEquals(ReleaseNoteBlock.CodeBlock("apksigner verify app.apk"), blocks[6])
    }

    @Test
    fun parsesInlineBoldCodeAndLinksWithoutLeakingRawMarkers() {
        val tokens = parseInlineTokens("修复 **MagicDNS 与 `tsnet` 解析**，查看 [发布页](https://example.com/r) 详情。")
        assertEquals(
            listOf(
                InlineToken.Plain("修复 "),
                InlineToken.Bold("MagicDNS 与 "),
                InlineToken.Code("tsnet"),
                InlineToken.Bold(" 解析"),
                InlineToken.Plain("，查看 "),
                InlineToken.Link("发布页", "https://example.com/r"),
                InlineToken.Plain(" 详情。"),
            ),
            tokens,
        )

        val renderedText = tokens.joinToString("") {
            when (it) {
                is InlineToken.Plain -> it.text
                is InlineToken.Bold -> it.text
                is InlineToken.Code -> it.text
                is InlineToken.Link -> it.label
            }
        }
        assertFalse(renderedText.contains("**"))
        assertFalse(renderedText.contains("`"))
        assertFalse(renderedText.contains("https://"))
    }
}
