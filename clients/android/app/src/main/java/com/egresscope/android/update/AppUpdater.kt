package com.egresscope.android.update

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.os.Build
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.net.InetSocketAddress
import java.net.Proxy
import java.security.MessageDigest
import java.util.Locale
import java.util.concurrent.TimeUnit
import kotlin.coroutines.coroutineContext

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
    val sha256DownloadUrl: String? = null,
)

data class UpdateUiState(
    val checking: Boolean = false,
    val checkedOnce: Boolean = false,
    val upToDate: Boolean = false,
    val available: AppUpdateInfo? = null,
    val downloading: Boolean = false,
    val downloadProgress: Float? = null,
    val downloadedApkPath: String? = null,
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

    fun parseExpectedSha256(sumsText: String, fileName: String): String? {
        val target = fileName.trim()
        if (target.isEmpty()) return null
        val hexRegex = Regex("^[0-9a-fA-F]{64}$")
        for (rawLine in sumsText.lineSequence()) {
            val line = rawLine.trim()
            if (line.isEmpty() || line.startsWith("#")) continue
            val parts = line.split(Regex("\\s+"), limit = 2)
            if (parts.size < 2) continue
            val hash = parts[0].trim()
            val name = parts[1].trim().removePrefix("*").substringAfterLast('/')
            if (name == target && hexRegex.matches(hash)) {
                return hash.lowercase(Locale.US)
            }
        }
        return null
    }

    fun sha256Hex(file: File): String {
        val digest = MessageDigest.getInstance("SHA-256")
        file.inputStream().buffered(64 * 1024).use { input ->
            val buf = ByteArray(64 * 1024)
            while (true) {
                val n = input.read(buf)
                if (n <= 0) break
                digest.update(buf, 0, n)
            }
        }
        return digest.digest().joinToString("") { "%02x".format(Locale.US, it) }
    }

    fun buildInstallApkIntent(context: Context, apkFile: File): Intent {
        val uri = FileProvider.getUriForFile(
            context,
            "${context.packageName}.fileprovider",
            apkFile,
        )
        return Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, "application/vnd.android.package-archive")
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
    }

    fun installApk(context: Context, apkFile: File) {
        val viaSession = runCatching {
            val installer = context.packageManager.packageInstaller
            val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply {
                setAppPackageName(context.packageName)
                if (apkFile.length() > 0L) setSize(apkFile.length())
            }
            val sessionId = installer.createSession(params)
            installer.openSession(sessionId).use { session ->
                apkFile.inputStream().buffered(64 * 1024).use { input ->
                    session.openWrite("egresscope.apk", 0, apkFile.length()).use { output ->
                        input.copyTo(output)
                        session.fsync(output)
                    }
                }
                val callbackIntent = Intent(context, InstallResultReceiver::class.java).apply {
                    setPackage(context.packageName)
                    putExtra(InstallResultReceiver.EXTRA_APK_PATH, apkFile.absolutePath)
                }
                val flags = PendingIntent.FLAG_UPDATE_CURRENT or if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    PendingIntent.FLAG_MUTABLE
                } else {
                    0
                }
                val pending = PendingIntent.getBroadcast(context, sessionId, callbackIntent, flags)
                session.commit(pending.intentSender)
            }
        }
        if (viaSession.isFailure) {
            context.startActivity(buildInstallApkIntent(context, apkFile))
        }
    }

    private fun buildClient(proxyPort: Int?, readTimeoutSec: Long): OkHttpClient {
        val builder = OkHttpClient.Builder()
            .connectTimeout(12, TimeUnit.SECONDS)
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
        val sumsAsset = release.assets.firstOrNull {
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
            sha256DownloadUrl = sumsAsset?.downloadUrl,
        )
    }

    suspend fun downloadUpdateApk(
        info: AppUpdateInfo,
        cacheDir: File,
        proxyPort: Int?,
        onProgress: (Float?) -> Unit,
    ): File = withContext(Dispatchers.IO) {
        val safeName = info.apkName.substringAfterLast('/').ifBlank { "Egresscope-${info.versionName}.apk" }
        val updatesDir = File(cacheDir, "updates").apply { mkdirs() }
        val targetFile = File(updatesDir, safeName)
        val partFile = File(updatesDir, "$safeName.part")

        // Remove stale APKs from previous versions to avoid wasting app cache space.
        updatesDir.listFiles()?.forEach { f ->
            if (f != targetFile && f != partFile) {
                runCatching { f.delete() }
            }
        }

        val expectedSha256: String? = info.sha256DownloadUrl?.takeIf { it.isNotBlank() }?.let { sumsUrl ->
            runCatching {
                executeWithProxyFallback(proxyPort, readTimeoutSec = 15) { client ->
                    val req = Request.Builder()
                        .url(sumsUrl)
                        .header("User-Agent", "Egresscope-Android/${info.versionName}")
                        .get()
                        .build()
                    client.newCall(req).execute().use { resp ->
                        if (!resp.isSuccessful) "" else resp.body?.string().orEmpty()
                    }
                }
            }.getOrNull()?.let { parseExpectedSha256(it, safeName) }
        }

        // Reuse existing downloaded file if size and SHA-256 already match.
        if (targetFile.isFile && targetFile.length() > 0L &&
            (info.apkSizeBytes <= 0L || targetFile.length() == info.apkSizeBytes)
        ) {
            val hashOk = expectedSha256 == null || runCatching { sha256Hex(targetFile) == expectedSha256 }.getOrDefault(false)
            if (hashOk) {
                onProgress(1f)
                return@withContext targetFile
            }
        }

        runCatching { partFile.delete() }
        onProgress(0f)

        executeWithProxyFallback(proxyPort, readTimeoutSec = 90) { client ->
            val req = Request.Builder()
                .url(info.apkDownloadUrl)
                .header("User-Agent", "Egresscope-Android/${info.versionName}")
                .get()
                .build()
            client.newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) {
                    throw IllegalStateException("下载安装包失败 (HTTP ${resp.code})")
                }
                val body = resp.body ?: throw IllegalStateException("安装包响应为空")
                val total = body.contentLength().takeIf { it > 0L } ?: info.apkSizeBytes
                val digest = MessageDigest.getInstance("SHA-256")
                var downloaded = 0L
                var lastReportedPermille = -1

                body.byteStream().use { input ->
                    partFile.outputStream().buffered(64 * 1024).use { output ->
                        val buf = ByteArray(32 * 1024)
                        while (true) {
                            coroutineContext.ensureActive()
                            val n = input.read(buf)
                            if (n <= 0) break
                            output.write(buf, 0, n)
                            digest.update(buf, 0, n)
                            downloaded += n
                            if (total > 0L) {
                                val permille = ((downloaded * 1000L) / total).toInt().coerceIn(0, 1000)
                                if (permille != lastReportedPermille) {
                                    lastReportedPermille = permille
                                    onProgress(permille / 1000f)
                                }
                            } else {
                                onProgress(null)
                            }
                        }
                        output.flush()
                    }
                }

                if (downloaded <= 0L || (info.apkSizeBytes > 0L && downloaded != info.apkSizeBytes)) {
                    runCatching { partFile.delete() }
                    throw IllegalStateException("安装包下载不完整（已接收 $downloaded 字节）")
                }

                val actualSha256 = digest.digest().joinToString("") { "%02x".format(Locale.US, it) }
                if (expectedSha256 != null && actualSha256 != expectedSha256) {
                    runCatching { partFile.delete() }
                    throw IllegalStateException("安装包 SHA-256 校验未通过，请重新下载")
                }
            }
        }

        runCatching { targetFile.delete() }
        if (!partFile.renameTo(targetFile)) {
            partFile.copyTo(targetFile, overwrite = true)
            runCatching { partFile.delete() }
        }
        onProgress(1f)
        targetFile
    }
}
