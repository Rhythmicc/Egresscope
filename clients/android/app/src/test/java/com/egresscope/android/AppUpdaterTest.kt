package com.egresscope.android

import com.egresscope.android.update.AppUpdater
import com.egresscope.android.update.GitHubAssetDto
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AppUpdaterTest {

    @Test
    fun normalizeAndCompareVersions() {
        assertEquals("0.1.3", AppUpdater.normalizeVersion("app-v0.1.3"))
        assertEquals("0.1.10", AppUpdater.normalizeVersion("v0.1.10-rc1"))
        assertEquals("1.2.0", AppUpdater.normalizeVersion("1.2.0"))

        assertTrue(AppUpdater.isNewerVersion("app-v0.1.10", "0.1.2"))
        assertTrue(AppUpdater.isNewerVersion("app-v0.2.0", "0.1.9"))
        assertTrue(AppUpdater.isNewerVersion("v1.0.0", "0.9.9"))
        assertFalse(AppUpdater.isNewerVersion("app-v0.1.3", "0.1.3"))
        assertFalse(AppUpdater.isNewerVersion("app-v0.1.2", "0.1.3"))
    }

    @Test
    fun selectBestApkForDeviceAbi() {
        val assets = listOf(
            GitHubAssetDto("Egresscope-v0.1.3-macos-arm64.dmg", 40_000_000, "https://example.com/mac.dmg"),
            GitHubAssetDto("Egresscope-v0.1.3-android-universal.apk", 60_000_000, "https://example.com/univ.apk"),
            GitHubAssetDto("Egresscope-v0.1.3-android-arm64-v8a.apk", 37_000_000, "https://example.com/arm64.apk"),
        )

        val armPick = AppUpdater.selectApkAsset(assets, arrayOf("arm64-v8a", "armeabi-v7a"))
        assertNotNull(armPick)
        assertEquals("Egresscope-v0.1.3-android-arm64-v8a.apk", armPick!!.name)

        val x86Pick = AppUpdater.selectApkAsset(assets, arrayOf("x86_64"))
        assertNotNull(x86Pick)
        assertEquals("Egresscope-v0.1.3-android-universal.apk", x86Pick!!.name)
    }

    @Test
    fun parseSha256SumsMatchesExactAsset() {
        val sums = """
            cbf7bc8b8a89778dffe7f513264ae2212a485fd8b53db524e311e4026dc05404  Egresscope-v0.1.0-macos-arm64.dmg
            ddc6d1f38e37ca9237df614994a87fb3ca5d3d8c6b4c1bc7a60d472dd9a80573  Egresscope-v0.1.2-android-arm64-v8a.apk
        """.trimIndent()

        assertEquals(
            "ddc6d1f38e37ca9237df614994a87fb3ca5d3d8c6b4c1bc7a60d472dd9a80573",
            AppUpdater.parseSha256ForFile(sums, "Egresscope-v0.1.2-android-arm64-v8a.apk"),
        )
        assertNull(AppUpdater.parseSha256ForFile(sums, "missing.apk"))
    }
}
