package com.egresscope.android

import com.egresscope.android.update.AppUpdater
import com.egresscope.android.update.GitHubAssetDto
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AppUpdaterTest {

    @Test
    fun normalizeAndCompareVersions() {
        assertEquals("0.1.4", AppUpdater.normalizeVersion("app-v0.1.4"))
        assertEquals("0.1.10", AppUpdater.normalizeVersion("v0.1.10-rc1"))
        assertEquals("1.2.0", AppUpdater.normalizeVersion("1.2.0"))

        assertTrue(AppUpdater.isNewerVersion("app-v0.1.10", "0.1.2"))
        assertTrue(AppUpdater.isNewerVersion("app-v0.2.0", "0.1.9"))
        assertTrue(AppUpdater.isNewerVersion("v1.0.0", "0.9.9"))
        assertFalse(AppUpdater.isNewerVersion("app-v0.1.4", "0.1.4"))
        assertFalse(AppUpdater.isNewerVersion("app-v0.1.3", "0.1.4"))
    }

    @Test
    fun selectBestApkForDeviceAbi() {
        val assets = listOf(
            GitHubAssetDto("Egresscope-v0.1.4-macos-arm64.dmg", 40_000_000, "https://example.com/mac.dmg"),
            GitHubAssetDto("Egresscope-v0.1.4-android-universal.apk", 60_000_000, "https://example.com/univ.apk"),
            GitHubAssetDto("Egresscope-v0.1.4-android-arm64-v8a.apk", 37_000_000, "https://example.com/arm64.apk"),
        )

        val armPick = AppUpdater.selectApkAsset(assets, arrayOf("arm64-v8a", "armeabi-v7a"))
        assertNotNull(armPick)
        assertEquals("Egresscope-v0.1.4-android-arm64-v8a.apk", armPick!!.name)

        val x86Pick = AppUpdater.selectApkAsset(assets, arrayOf("x86_64"))
        assertNotNull(x86Pick)
        assertEquals("Egresscope-v0.1.4-android-universal.apk", x86Pick!!.name)
    }
}
