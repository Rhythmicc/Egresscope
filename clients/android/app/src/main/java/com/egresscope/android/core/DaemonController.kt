package com.egresscope.android.core

import android.content.Context
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import java.io.File

@Serializable
data class NativeStartResult(
    val ok: Boolean = false,
    val port: Int = 19098,
    val token: String = "",
    val error: String = "",
)

@Serializable
data class NativeOpResult(
    val ok: Boolean = false,
    val error: String = "",
)

data class DaemonConnectionInfo(
    val running: Boolean = false,
    val port: Int = 19098,
    val token: String = "",
    val error: String? = null,
)

object DaemonController {
    private val json = Json { ignoreUnknownKeys = true; coerceInputValues = true }
    private val lock = Any()

    private val _connection = MutableStateFlow(DaemonConnectionInfo())
    val connection: StateFlow<DaemonConnectionInfo> = _connection.asStateFlow()

    private val _vpnActive = MutableStateFlow(false)
    val vpnActive: StateFlow<Boolean> = _vpnActive.asStateFlow()

    private val _vpnBusy = MutableStateFlow(false)
    val vpnBusy: StateFlow<Boolean> = _vpnBusy.asStateFlow()

    private val _lastVpnError = MutableStateFlow<String?>(null)
    val lastVpnError: StateFlow<String?> = _lastVpnError.asStateFlow()

    private val _hasConnectableConfig = MutableStateFlow(false)
    val hasConnectableConfig: StateFlow<Boolean> = _hasConnectableConfig.asStateFlow()

    fun setVpnState(active: Boolean, busy: Boolean = false) {
        _vpnActive.value = active
        _vpnBusy.value = busy
    }

    fun setVpnError(error: String?) {
        _lastVpnError.value = error
    }

    fun setHasConnectableConfig(ready: Boolean) {
        _hasConnectableConfig.value = ready
    }

    suspend fun ensureStarted(context: Context): DaemonConnectionInfo = withContext(Dispatchers.IO) {
        synchronized(lock) {
            val current = _connection.value
            if (current.running && current.token.isNotEmpty()) {
                return@withContext current
            }
            val appCtx = context.applicationContext
            val dataDir = File(appCtx.filesDir, "egresscope").apply { mkdirs() }
            val coreDir = File(dataDir, "core").apply { mkdirs() }
            seedGeoIPAsset(appCtx, File(coreDir, "geoip.metadb"))

            val raw = NativeBridge.nativeStartDaemon(dataDir.absolutePath, coreDir.absolutePath, 19098)
            val parsed = runCatching { json.decodeFromString<NativeStartResult>(raw) }
                .getOrElse { NativeStartResult(ok = false, error = it.message ?: "invalid native response") }

            val next = if (parsed.ok && parsed.token.isNotEmpty()) {
                DaemonConnectionInfo(running = true, port = parsed.port, token = parsed.token, error = null)
            } else {
                DaemonConnectionInfo(
                    running = false,
                    port = parsed.port,
                    token = "",
                    error = parsed.error.ifBlank { "启动本地内核守护进程失败" },
                )
            }
            _connection.value = next
            next
        }
    }

    fun attachVpnFd(masterFd: Int): NativeOpResult {
        val raw = NativeBridge.nativeAttachVpnFd(masterFd)
        return runCatching { json.decodeFromString<NativeOpResult>(raw) }
            .getOrElse { NativeOpResult(ok = false, error = it.message ?: "attachVpnFd parse failed") }
    }

    fun detachVpnFd(): NativeOpResult {
        val raw = NativeBridge.nativeDetachVpnFd()
        return runCatching { json.decodeFromString<NativeOpResult>(raw) }
            .getOrElse { NativeOpResult(ok = false, error = it.message ?: "detachVpnFd parse failed") }
    }

    private fun seedGeoIPAsset(context: Context, target: File) {
        if (target.exists() && target.length() > 0L) return
        runCatching {
            context.assets.open("geoip.metadb").use { input ->
                val tmp = File(target.parentFile, "geoip.metadb.tmp")
                tmp.outputStream().use { out -> input.copyTo(out) }
                tmp.renameTo(target)
            }
        }
    }
}
