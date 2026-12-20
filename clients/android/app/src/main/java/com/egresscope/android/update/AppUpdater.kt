package com.egresscope.android.update

import android.os.Build
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import okhttp3.OkHttpClient
import okhttp3.Request
import java.net.InetSocketAddress
import java.net.Proxy
import java.util.Locale
import java.util.concurrent.TimeUnit

@Serializable
data class GitHubAssetDto(
    val name: String = "",
    val size: Long = 0L,
    @SerialName("browser_download_url")
    val downloadUrl: String = "",
)

@Serializable
data class GitHubReleaseDto(
    @SerialName("tag_name")
    val tagName: String = "",
    val name: String = "",
    val body: String = "",
    @SerialName("html_url")
    val htmlUrl: String = "",
    val draft: Boolean = false,
    val prerelease: Boolean = false,
    val assets: List<GitHubAssetDto> = emptyList(),
)

data class AppUpdateInfo(
    val tagName: String,
    val versionName: String,
    val title: String,
    val releaseNotes: String,
    val htmlUrl: String,
    val apkName: String,
    val apkDownloadUrl: String,
    val apkSizeBytes: Long,
)

data class UpdateUiState(
    val checking: Boolean = false,
    val checkedOnce: Boolean = false,
    val upToDate: Boolean = false,
    val available: AppUpdateInfo? = null,
    val error: String? = null,
)

object AppUpdater {
    const val LATEST_RELEASE_API = "https://api.github.com/repos/Rhythmicc/Egresscope/releases/latest"

    private val json = Json {
        ignoreUnknownKeys = true
        coerceInputValues = true
    }

    fun normalizeVersion(raw: String): String {
        var s = raw.trim()
        if (s.lowercase(Locale.US).startsWith("app-")) {
            s = s.substring(4)
        }
        if (s.startsWith("v", ignoreCase = true)) {
            s = s.substring(1)
        }
        val dashIdx = s.indexOf('-')
        if (dashIdx > 0) {
            s = s.substring(0, dashIdx)
        }
        return s.trim()
    }

    fun isNewerVersion(remote: String, current: String): Boolean {
        val rParts = normalizeVersion(remote).split('.').map { it.toIntOrNull() ?: 0 }
        val cParts = normalizeVersion(current).split('.').map { it.toIntOrNull() ?: 0 }
        val maxLen = maxOf(rParts.size, cParts.size)
        for (i in 0 until maxLen) {
            val rv = rParts.getOrElse(i) { 0 }
            val cv = cParts.getOrElse(i) { 0 }
            if (rv != cv) return rv > cv
        }
        return false
    }

    fun selectApkAsset(assets: List<GitHubAssetDto>, supportedAbis: Array<String>): GitHubAssetDto? {
        val apks = assets.filter {
            it.name.endsWith(".apk", ignoreCase = true) && it.downloadUrl.isNotBlank()
        }
        if (apks.isEmpty()) return null
        val prefersArm64 = supportedAbis.any { it.equals("arm64-v8a", ignoreCase = true) }
        if (prefersArm64) {
            apks.firstOrNull { it.name.contains("arm64-v8a", ignoreCase = true) }?.let { return it }
        }
        apks.firstOrNull { it.name.contains("universal", ignoreCase = true) }?.let { return it }
        return apks.firstOrNull()
    }

    private fun buildClient(proxyPort: Int?, readTimeoutSec: Long): OkHttpClient {
        val builder = OkHttpClient.Builder()
            .connectTimeout(10, TimeUnit.SECONDS)
            .readTimeout(readTimeoutSec, TimeUnit.SECONDS)
            .followRedirects(true)
            .followSslRedirects(true)
        if (proxyPort != null && proxyPort in 1..65535) {
            builder.proxy(Proxy(Proxy.Type.HTTP, InetSocketAddress("127.0.0.1", proxyPort)))
        } else {
            builder.proxy(Proxy.NO_PROXY)
        }
        return builder.build()
    }

    private fun <T> executeWithProxyFallback(
        proxyPort: Int?,
        readTimeoutSec: Long,
        block: (OkHttpClient) -> T,
    ): T {
        if (proxyPort != null && proxyPort in 1..65535) {
            val viaProxy = runCatching { block(buildClient(proxyPort, readTimeoutSec)) }
            if (viaProxy.isSuccess) return viaProxy.getOrThrow()
        }
        return block(buildClient(null, readTimeoutSec))
    }

    suspend fun checkForUpdate(
        currentVersion: String,
        proxyPort: Int?,
        supportedAbis: Array<String> = Build.SUPPORTED_ABIS,
    ): AppUpdateInfo? = withContext(Dispatchers.IO) {
        val rawBody = executeWithProxyFallback(proxyPort, readTimeoutSec = 15) { client ->
            val req = Request.Builder()
                .url(LATEST_RELEASE_API)
                .header("Accept", "application/vnd.github+json")
                .header("User-Agent", "Egresscope-Android/$currentVersion")
                .get()
                .build()
            client.newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) {
                    throw IllegalStateException("GitHub API HTTP ${resp.code}")
                }
                resp.body?.string().orEmpty()
            }
        }

        val release = json.decodeFromString<GitHubReleaseDto>(rawBody)
        val remoteVer = normalizeVersion(release.tagName)
        if (remoteVer.isBlank() || !isNewerVersion(remoteVer, currentVersion)) {
            return@withContext null
        }
        val apkAsset = selectApkAsset(release.assets, supportedAbis)
            ?: throw IllegalStateException("发布页未找到适用于当前架构的 APK")

        AppUpdateInfo(
            tagName = release.tagName,
            versionName = remoteVer,
            title = release.name.ifBlank { "Egresscope v$remoteVer" },
            releaseNotes = release.body.trim(),
            htmlUrl = release.htmlUrl.ifBlank { "https://github.com/Rhythmicc/Egresscope/releases/latest" },
            apkName = apkAsset.name,
            apkDownloadUrl = apkAsset.downloadUrl,
            apkSizeBytes = apkAsset.size,
        )
    }
}
