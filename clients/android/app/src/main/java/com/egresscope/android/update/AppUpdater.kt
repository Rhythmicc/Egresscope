package com.egresscope.android.update

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.io.FileOutputStream
import java.net.InetSocketAddress
import java.net.Proxy
import java.security.MessageDigest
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
    val sha256SumsUrl: String?,
)

data class UpdateUiState(
    val checking: Boolean = false,
    val checkedOnce: Boolean = false,
    val upToDate: Boolean = false,
    val available: AppUpdateInfo? = null,
    val downloading: Boolean = false,
    val downloadProgress: Float = 0f,
    val downloadedBytes: Long = 0L,
    val totalBytes: Long = 0L,
    val downloadedApkPath: String? = null,
    val error: String? = null,
)

sealed interface InstallLaunchResult {
    data object Launched : InstallLaunchResult
    data object NeedsUnknownSourcesPermission : InstallLaunchResult
    data class Failed(val message: String) : InstallLaunchResult
}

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

    fun parseSha256ForFile(sumsContent: String, fileName: String): String? {
        val target = fileName.trim()
        if (target.isEmpty()) return null
        sumsContent.lineSequence().forEach { line ->
            val trimmed = line.trim()
            if (trimmed.isEmpty() || trimmed.startsWith("#")) return@forEach
            val parts = trimmed.split(Regex("\\s+"), limit = 2)
            if (parts.size == 2) {
                val hash = parts[0].lowercase(Locale.US)
                val name = parts[1].trim().removePrefix("*").substringAfterLast('/')
                if (hash.length == 64 && hash.all { it in '0'..'9' || it in 'a'..'f' } && name == target) {
                    return hash
                }
            }
        }
        return null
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
        val shaAsset = release.assets.firstOrNull {
            it.name.equals("SHA256SUMS.txt", ignoreCase = true) && it.downloadUrl.isNotBlank()
        }

        AppUpdateInfo(
            tagName = release.tagName,
            versionName = remoteVer,
            title = release.name.ifBlank { "Egresscope v$remoteVer" },
            releaseNotes = release.body.trim(),
            htmlUrl = release.htmlUrl.ifBlank { "https://github.com/Rhythmicc/Egresscope/releases/latest" },
            apkName = apkAsset.name,
            apkDownloadUrl = apkAsset.downloadUrl,
            apkSizeBytes = apkAsset.size,
            sha256SumsUrl = shaAsset?.downloadUrl,
        )
    }

    suspend fun downloadApk(
        context: Context,
        info: AppUpdateInfo,
        proxyPort: Int?,
        currentVersion: String,
        onProgress: (downloadedBytes: Long, totalBytes: Long) -> Unit,
    ): File = withContext(Dispatchers.IO) {
        val updatesDir = File(context.cacheDir, "updates").apply { mkdirs() }
        updatesDir.listFiles()?.filter { it.extension.equals("apk", ignoreCase = true) }?.forEach {
            runCatching { it.delete() }
        }
        val targetFile = File(updatesDir, info.apkName)
        val tempFile = File(updatesDir, "${info.apkName}.part")
        if (tempFile.exists()) tempFile.delete()

        val digest = MessageDigest.getInstance("SHA-256")
        executeWithProxyFallback(proxyPort, readTimeoutSec = 120) { client ->
            if (tempFile.exists()) tempFile.delete()
            digest.reset()

            val req = Request.Builder()
                .url(info.apkDownloadUrl)
                .header("User-Agent", "Egresscope-Android/$currentVersion")
                .get()
                .build()
            client.newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) {
                    throw IllegalStateException("下载安装包失败 (HTTP ${resp.code})")
                }
                val body = resp.body ?: throw IllegalStateException("安装包响应为空")
                val total = body.contentLength().takeIf { it > 0L } ?: info.apkSizeBytes
                var downloaded = 0L
                var lastEmit = 0L
                val buf = ByteArray(32 * 1024)
                body.byteStream().use { input ->
                    FileOutputStream(tempFile).use { out ->
                        while (true) {
                            val read = input.read(buf)
                            if (read < 0) break
                            out.write(buf, 0, read)
                            digest.update(buf, 0, read)
                            downloaded += read
                            val now = System.currentTimeMillis()
                            if (now - lastEmit >= 120L || (total > 0 && downloaded >= total)) {
                                lastEmit = now
                                onProgress(downloaded, total)
                            }
                        }
                    }
                }
                onProgress(downloaded, if (total > 0) total else downloaded)
            }
        }

        val actualSha = digest.digest().joinToString("") { "%02x".format(it) }
        if (!info.sha256SumsUrl.isNullOrBlank()) {
            val sumsText = runCatching {
                executeWithProxyFallback(proxyPort, readTimeoutSec = 15) { client ->
                    val req = Request.Builder()
                        .url(info.sha256SumsUrl)
                        .header("User-Agent", "Egresscope-Android/$currentVersion")
                        .get()
                        .build()
                    client.newCall(req).execute().use { resp ->
                        if (!resp.isSuccessful) throw IllegalStateException("HTTP ${resp.code}")
                        resp.body?.string().orEmpty()
                    }
                }
            }.getOrNull()
            val expectedSha = sumsText?.let { parseSha256ForFile(it, info.apkName) }
            if (expectedSha != null && !expectedSha.equals(actualSha, ignoreCase = true)) {
                tempFile.delete()
                throw IllegalStateException("安装包 SHA-256 校验失败，已终止安装")
            }
        }

        if (targetFile.exists()) targetFile.delete()
        if (!tempFile.renameTo(targetFile)) {
            tempFile.copyTo(targetFile, overwrite = true)
            tempFile.delete()
        }
        targetFile
    }

    fun launchApkInstall(context: Context, apkFile: File): InstallLaunchResult {
        if (!apkFile.exists()) {
            return InstallLaunchResult.Failed("安装包文件不存在，请重新下载")
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && !context.packageManager.canRequestPackageInstalls()) {
            return runCatching {
                val permIntent = Intent(
                    Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                    Uri.parse("package:${context.packageName}"),
                ).apply {
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                }
                context.startActivity(permIntent)
                InstallLaunchResult.NeedsUnknownSourcesPermission
            }.getOrElse {
                InstallLaunchResult.Failed("无法打开未知来源安装授权页: ${it.message}")
            }
        }

        return runCatching {
            val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", apkFile)
            val intent = Intent(Intent.ACTION_VIEW).apply {
                setDataAndType(uri, "application/vnd.android.package-archive")
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            context.startActivity(intent)
            InstallLaunchResult.Launched
        }.getOrElse {
            InstallLaunchResult.Failed("拉起系统安装器失败: ${it.message}")
        }
    }
}
