package com.egresscope.android.ui

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import com.egresscope.android.BuildConfig
import com.egresscope.android.core.DaemonController
import com.egresscope.android.data.ConnectionItem
import com.egresscope.android.data.DaemonClient
import com.egresscope.android.data.DaemonStatus
import com.egresscope.android.data.LogEntry
import com.egresscope.android.data.ProfileItem
import com.egresscope.android.data.ProxyNode
import com.egresscope.android.data.RuleSetItem
import com.egresscope.android.data.RulesWorkspace
import com.egresscope.android.data.TailscalePingResult
import com.egresscope.android.data.TrafficSample
import com.egresscope.android.update.AppUpdater
import com.egresscope.android.update.InstallLaunchResult
import com.egresscope.android.update.UpdateUiState
import java.io.File
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonPrimitive

data class EgresscopeUiState(
    val daemonReady: Boolean = false,
    val daemonError: String? = null,
    val vpnActive: Boolean = false,
    val vpnBusy: Boolean = false,
    val status: DaemonStatus = DaemonStatus(),
    val trafficHistory: List<TrafficSample> = emptyList(),
    val profiles: List<ProfileItem> = emptyList(),
    val activeProfileId: String = "",
    val proxies: Map<String, ProxyNode> = emptyMap(),
    val rules: RulesWorkspace = RulesWorkspace(),
    val connections: List<ConnectionItem> = emptyList(),
    val logs: List<LogEntry> = emptyList(),
    val busyAction: Boolean = false,
    val testingGroup: String? = null,
    val lastPing: TailscalePingResult? = null,
    val update: UpdateUiState = UpdateUiState(),
    val toastMessage: String? = null,
)

class EgresscopeViewModel(application: Application) : AndroidViewModel(application) {
    private val _uiState = MutableStateFlow(EgresscopeUiState())
    val uiState: StateFlow<EgresscopeUiState> = _uiState.asStateFlow()

    @Volatile
    private var client: DaemonClient? = null
    private var pollJob: Job? = null
    private var toastJob: Job? = null
    private var autoUpdateChecked = false

    init {
        viewModelScope.launch {
            DaemonController.vpnActive.collect { active ->
                _uiState.update { it.copy(vpnActive = active) }
            }
        }
        viewModelScope.launch {
            DaemonController.vpnBusy.collect { busy ->
                _uiState.update { it.copy(vpnBusy = busy) }
            }
        }
        viewModelScope.launch {
            DaemonController.lastVpnError.collect { err ->
                if (!err.isNullOrBlank()) {
                    showToast(err)
                    DaemonController.setVpnError(null)
                }
            }
        }
        bootstrap()
    }

    fun bootstrap() {
        viewModelScope.launch {
            val info = DaemonController.ensureStarted(getApplication())
            if (info.running && info.token.isNotEmpty()) {
                client = DaemonClient(info.port, info.token)
                _uiState.update { it.copy(daemonReady = true, daemonError = null) }
                refreshAll()
                startPolling()
                if (!autoUpdateChecked) {
                    autoUpdateChecked = true
                    viewModelScope.launch {
                        delay(3500)
                        checkForUpdates(silent = true)
                    }
                }
            } else {
                _uiState.update { it.copy(daemonReady = false, daemonError = info.error ?: "守护进程未启动") }
            }
        }
    }

    private fun startPolling() {
        pollJob?.cancel()
        pollJob = viewModelScope.launch {
            var tick = 0
            while (isActive) {
                val c = client
                if (c != null) {
                    runCatching { c.getStatus() }.onSuccess { st ->
                        DaemonController.setHasConnectableConfig(st.activeProfile != null || st.tailscale.enabled)
                        _uiState.update { prev ->
                            val hist = (prev.trafficHistory + st.traffic).takeLast(36)
                            prev.copy(
                                daemonReady = true,
                                daemonError = null,
                                status = st,
                                trafficHistory = hist,
                            )
                        }
                    }
                    if (tick % 4 == 0) {
                        runCatching { c.getConnections() }.onSuccess { conn ->
                            _uiState.update { it.copy(connections = conn.connections) }
                        }
                    }
                    if (tick % 6 == 0) {
                        runCatching { c.getLogs() }.onSuccess { l ->
                            _uiState.update { it.copy(logs = l.logs.asReversed()) }
                        }
                    }
                    tick++
                }
                delay(1200)
            }
        }
    }

    fun refreshAll() {
        val c = client ?: return
        viewModelScope.launch {
            runCatching { c.getStatus() }.onSuccess { st ->
                DaemonController.setHasConnectableConfig(st.activeProfile != null || st.tailscale.enabled)
                _uiState.update { it.copy(status = st, daemonReady = true) }
            }
            runCatching { c.getProfiles() }.onSuccess { resp ->
                _uiState.update { it.copy(profiles = resp.profiles, activeProfileId = resp.activeProfileId) }
            }
            runCatching { c.getProxies() }.onSuccess { resp ->
                _uiState.update { it.copy(proxies = resp.proxies) }
            }
            runCatching { c.getRules() }.onSuccess { ws ->
                _uiState.update { it.copy(rules = ws) }
            }
            runCatching { c.getConnections() }.onSuccess { resp ->
                _uiState.update { it.copy(connections = resp.connections) }
            }
            runCatching { c.getLogs() }.onSuccess { resp ->
                _uiState.update { it.copy(logs = resp.logs.asReversed()) }
            }
        }
    }

    fun showToast(msg: String) {
        toastJob?.cancel()
        _uiState.update { it.copy(toastMessage = msg) }
        toastJob = viewModelScope.launch {
            delay(2800)
            _uiState.update { it.copy(toastMessage = null) }
        }
    }

    private fun runAction(successMsg: String? = null, block: suspend (DaemonClient) -> Unit) {
        val c = client ?: run {
            showToast("本地核心尚未就绪")
            return
        }
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = true) }
            runCatching { block(c) }
                .onSuccess {
                    if (!successMsg.isNullOrBlank()) showToast(successMsg)
                    refreshAll()
                }
                .onFailure { err ->
                    showToast(err.message ?: "操作失败")
                }
            _uiState.update { it.copy(busyAction = false) }
        }
    }

    fun setMode(mode: String) = runAction("已切换模式：$mode") { it.setMode(mode) }

    fun selectProxy(group: String, target: String) = runAction("已切换 $group → $target") {
        it.selectProxy(group, target)
    }

    fun testGroupDelay(group: String) {
        val c = client ?: return
        viewModelScope.launch {
            _uiState.update { it.copy(testingGroup = group) }
            runCatching { c.testGroupDelay(group) }
                .onSuccess {
                    showToast("测速完成（${it.size} 个节点）")
                    runCatching { c.getProxies() }.onSuccess { resp ->
                        _uiState.update { st -> st.copy(proxies = resp.proxies) }
                    }
                }
                .onFailure { showToast(it.message ?: "测速失败") }
            _uiState.update { it.copy(testingGroup = null) }
        }
    }

    fun addSubscription(name: String, url: String) = runAction("订阅已导入并生效") {
        it.addSubscription(name, url)
    }

    fun addLocalYaml(name: String, content: String) = runAction("本地配置已导入") {
        it.addLocalYaml(name, content)
    }

    fun editProfile(id: String, name: String, url: String?) = runAction("订阅已更新") {
        it.editProfile(id, name, url)
    }

    fun updateProfileTailscale(id: String, name: String, upstream: String, disabled: Boolean) = runAction("已更新该订阅的组网上游") {
        it.editProfile(id = id, name = name, tailscaleUpstream = upstream, tailscaleDisabled = disabled)
    }

    fun refreshProfile(id: String) = runAction("订阅已刷新") { it.refreshProfile(id) }

    fun activateProfile(id: String) = runAction("已切换订阅") { it.activateProfile(id) }

    fun deleteProfile(id: String) = runAction("订阅已删除") { it.deleteProfile(id) }

    fun addCustomRule(content: String, placement: String, note: String) = runAction("规则已添加并热重载") { c ->
        val ws = c.addCustomRule(content, placement, note)
        _uiState.update { it.copy(rules = ws) }
    }

    fun updateCustomRule(id: String, content: String, placement: String, note: String, enabled: Boolean) = runAction("规则已更新并热重载") { c ->
        val ws = c.updateCustomRule(id, content, placement, note, enabled)
        _uiState.update { it.copy(rules = ws) }
    }

    fun deleteCustomRule(id: String) = runAction("规则已删除") { c ->
        val ws = c.deleteCustomRule(id)
        _uiState.update { it.copy(rules = ws) }
    }

    fun moveCustomRule(id: String, direction: String) = runAction { c ->
        val ws = c.moveCustomRule(id, direction)
        _uiState.update { it.copy(rules = ws) }
    }

    fun saveRuleSet(item: RuleSetItem, isNew: Boolean) = runAction(if (isNew) "规则集已添加" else "规则集已更新") { c ->
        val ws = if (isNew) c.addRuleSet(item) else c.updateRuleSet(item)
        _uiState.update { it.copy(rules = ws) }
    }

    fun deleteRuleSet(id: String) = runAction("规则集已删除") { c ->
        val ws = c.deleteRuleSet(id)
        _uiState.update { it.copy(rules = ws) }
    }

    fun moveRuleSet(id: String, direction: String) = runAction { c ->
        val ws = c.moveRuleSet(id, direction)
        _uiState.update { it.copy(rules = ws) }
    }

    fun refreshRuleSets() = runAction("远端规则集已刷新") { c ->
        val ws = c.refreshRuleSets()
        _uiState.update { it.copy(rules = ws) }
    }

    fun resetRuleSets() = runAction("已恢复默认规则集") { c ->
        val ws = c.resetRuleSets()
        _uiState.update { it.copy(rules = ws) }
    }

    fun updateTailscale(
        enabled: Boolean,
        hostname: String,
        controlUrl: String,
        authKey: String?,
        acceptRoutes: Boolean,
        acceptDns: Boolean,
        defaultUpstream: String,
    ) = runAction("Tailscale 配置已应用") {
        it.updateTailscale(enabled, hostname, controlUrl, authKey, acceptRoutes, acceptDns, defaultUpstream)
    }

    fun loginTailscale() = runAction("正在获取登录链接…") { it.loginTailscale() }

    fun logoutTailscale() = runAction("已退出 Tailscale") { it.logoutTailscale() }

    fun setTailscaleExitNode(node: String) = runAction("Exit Node 已更新") { it.setTailscaleExitNode(node) }

    fun pingPeer(addr: String) {
        val c = client ?: return
        viewModelScope.launch {
            runCatching { c.pingTailscalePeer(addr) }
                .onSuccess { res ->
                    _uiState.update { it.copy(lastPing = res) }
                    val msg = if (res.ok) "${res.target}: ${"%.1f".format(res.latencyMs)} ms (${res.via})" else "Ping 失败: ${res.error}"
                    showToast(msg)
                }
                .onFailure { showToast(it.message ?: "Ping 失败") }
        }
    }

    fun closeConnection(id: String) = runAction("已断开连接") { it.closeConnection(id) }

    fun closeAllConnections() = runAction("已断开全部连接") { it.closeAllConnections() }

    fun refreshDiagnostics() = runAction("正在检测出口与服务连通性") { c ->
        c.refreshEgress()
        c.checkServices()
    }

    fun updateGeoIP() = runAction("GeoIP 数据库已更新") { it.updateGeoIP() }

    fun checkForUpdates(silent: Boolean = false) {
        if (_uiState.value.update.checking || _uiState.value.update.downloading) return
        val st = _uiState.value.status
        val proxyPort = st.settings.mixedPort.takeIf { st.running && it > 0 }
        viewModelScope.launch {
            _uiState.update {
                it.copy(
                    update = it.update.copy(
                        checking = true,
                        error = if (silent) it.update.error else null,
                    )
                )
            }
            runCatching {
                AppUpdater.checkForUpdate(
                    currentVersion = BuildConfig.VERSION_NAME,
                    proxyPort = proxyPort,
                )
            }.onSuccess { info ->
                _uiState.update {
                    val prevPath = it.update.downloadedApkPath?.takeIf { path ->
                        info != null && File(path).name == info.apkName && File(path).exists()
                    }
                    it.copy(
                        update = it.update.copy(
                            checking = false,
                            checkedOnce = true,
                            upToDate = info == null,
                            available = info,
                            downloadedApkPath = prevPath,
                            error = null,
                        )
                    )
                }
                if (!silent) {
                    if (info != null) {
                        showToast("发现新版本 v${info.versionName}")
                    } else {
                        showToast("当前已是最新版本 (v${BuildConfig.VERSION_NAME})")
                    }
                }
            }.onFailure { err ->
                _uiState.update {
                    it.copy(
                        update = it.update.copy(
                            checking = false,
                            checkedOnce = true,
                            error = if (silent) it.update.error else (err.message ?: "检查更新失败"),
                        )
                    )
                }
                if (!silent) {
                    showToast("检查更新失败: ${err.message ?: "网络异常"}")
                }
            }
        }
    }

    fun downloadUpdate() {
        val info = _uiState.value.update.available ?: return
        if (_uiState.value.update.downloading) return
        val st = _uiState.value.status
        val proxyPort = st.settings.mixedPort.takeIf { st.running && it > 0 }
        viewModelScope.launch {
            _uiState.update {
                it.copy(
                    update = it.update.copy(
                        downloading = true,
                        downloadProgress = 0f,
                        downloadedBytes = 0L,
                        totalBytes = info.apkSizeBytes,
                        error = null,
                    )
                )
            }
            runCatching {
                AppUpdater.downloadApk(
                    context = getApplication(),
                    info = info,
                    proxyPort = proxyPort,
                    currentVersion = BuildConfig.VERSION_NAME,
                ) { downloaded, total ->
                    val progress = if (total > 0L) (downloaded.toFloat() / total.toFloat()).coerceIn(0f, 1f) else 0f
                    _uiState.update { prev ->
                        prev.copy(
                            update = prev.update.copy(
                                downloadedBytes = downloaded,
                                totalBytes = total,
                                downloadProgress = progress,
                            )
                        )
                    }
                }
            }.onSuccess { apkFile ->
                _uiState.update {
                    it.copy(
                        update = it.update.copy(
                            downloading = false,
                            downloadProgress = 1f,
                            downloadedApkPath = apkFile.absolutePath,
                            error = null,
                        )
                    )
                }
                installDownloadedUpdate()
            }.onFailure { err ->
                _uiState.update {
                    it.copy(
                        update = it.update.copy(
                            downloading = false,
                            error = err.message ?: "下载失败",
                        )
                    )
                }
                showToast("下载更新失败: ${err.message ?: "网络异常"}")
            }
        }
    }

    fun installDownloadedUpdate() {
        val path = _uiState.value.update.downloadedApkPath ?: return
        when (val result = AppUpdater.launchApkInstall(getApplication(), File(path))) {
            InstallLaunchResult.Launched -> showToast("正在打开系统安装程序…")
            InstallLaunchResult.NeedsUnknownSourcesPermission -> showToast("请先允许「安装未知应用」权限，返回后再点立即安装")
            is InstallLaunchResult.Failed -> showToast(result.message)
        }
    }

    fun updateCoreSettings(mixedPort: Int, allowLan: Boolean, tunStack: String, logLevel: String) = runAction("核心设置已应用") {
        it.updateSettings(
            mapOf(
                "mixedPort" to JsonPrimitive(mixedPort),
                "allowLan" to JsonPrimitive(allowLan),
                "tunStack" to JsonPrimitive(tunStack),
                "logLevel" to JsonPrimitive(logLevel),
            )
        )
    }
}
