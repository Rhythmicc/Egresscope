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
import com.egresscope.android.data.RouteTraceResult
import com.egresscope.android.data.RuleSetItem
import com.egresscope.android.data.RulesWorkspace
import com.egresscope.android.data.SmartStatus
import com.egresscope.android.data.TailscalePingResult
import com.egresscope.android.data.TrafficSample
import com.egresscope.android.service.EgresscopeVpnService
import com.egresscope.android.update.AppUpdater
import com.egresscope.android.update.UpdateUiState
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonPrimitive
import java.io.File

data class EgresscopeUiState(
    val daemonReady: Boolean = false,
    val daemonError: String? = null,
    val vpnActive: Boolean = false,
    val vpnBusy: Boolean = false,
    val status: DaemonStatus = DaemonStatus(),
    val trafficHistory: List<TrafficSample> = emptyList(),
    val profiles: List<ProfileItem> = emptyList(),
    val activeProfileId: String = "",
    val activeProfileIds: List<String> = emptyList(),
    val proxies: Map<String, ProxyNode> = emptyMap(),
    val smartStatus: SmartStatus = SmartStatus(),
    val rules: RulesWorkspace = RulesWorkspace(),
    val routeTrace: RouteTraceResult? = null,
    val tracingRoute: Boolean = false,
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
                        DaemonController.setHasConnectableConfig(st.hasActiveProfile || st.tailscale.enabled)
                        _uiState.update { prev ->
                            val hist = (prev.trafficHistory + st.traffic).takeLast(36)
                            val nextIds = st.activeProfileIds.ifEmpty { st.activeProfile?.id?.let(::listOf).orEmpty() }
                            prev.copy(
                                daemonReady = true,
                                daemonError = null,
                                status = st,
                                activeProfileId = nextIds.firstOrNull().orEmpty(),
                                activeProfileIds = nextIds,
                                trafficHistory = hist,
                            )
                        }
                    }
                    if (tick % 4 == 0) {
                        runCatching { c.getConnections() }.onSuccess { conn ->
                            _uiState.update { it.copy(connections = conn.connections) }
                        }
                        runCatching { c.getSmartStatus() }.onSuccess { smart ->
                            _uiState.update { it.copy(smartStatus = smart) }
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
                DaemonController.setHasConnectableConfig(st.hasActiveProfile || st.tailscale.enabled)
                val nextIds = st.activeProfileIds.ifEmpty { st.activeProfile?.id?.let(::listOf).orEmpty() }
                _uiState.update { it.copy(status = st, activeProfileIds = nextIds, daemonReady = true) }
            }
            runCatching { c.getProfiles() }.onSuccess { resp ->
                val effectiveIds = resp.activeProfileIds.ifEmpty {
                    if (resp.activeProfileId.isNotBlank()) listOf(resp.activeProfileId) else emptyList()
                }
                _uiState.update { it.copy(profiles = resp.profiles, activeProfileId = resp.activeProfileId, activeProfileIds = effectiveIds) }
            }
            runCatching { c.getProxies() }.onSuccess { resp ->
                _uiState.update { it.copy(proxies = resp.proxies) }
            }
            runCatching { c.getSmartStatus() }.onSuccess { smart ->
                _uiState.update { it.copy(smartStatus = smart) }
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

    fun refreshSmart() {
        val c = client ?: return
        viewModelScope.launch {
            runCatching { c.getSmartStatus() }.onSuccess { smart ->
                _uiState.update { it.copy(smartStatus = smart) }
            }
        }
    }

    fun resetSmart(group: String? = null) = runAction(
        if (group.isNullOrBlank()) "已重置全部智能选路学习数据" else "已重置 $group 学习数据"
    ) { c ->
        val next = c.resetSmart(group)
        _uiState.update { it.copy(smartStatus = next) }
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

    fun refreshProfile(id: String) = runAction("订阅已刷新") { it.refreshProfile(id) }

    fun activateProfile(id: String) = runAction("已切换订阅") { it.activateProfile(id) }

    fun toggleProfile(id: String, enabled: Boolean) = runAction(
        if (enabled) "已加入节点池" else "已移出节点池",
    ) { it.toggleProfile(id, enabled) }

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

    fun traceRoute(target: String, network: String = "tcp") {
        val trimmed = target.trim()
        val c = client ?: run {
            showToast("本地核心尚未就绪")
            return
        }
        if (trimmed.isEmpty() || _uiState.value.tracingRoute) return
        viewModelScope.launch {
            _uiState.update { it.copy(tracingRoute = true) }
            runCatching { c.traceRoute(trimmed, network = network) }
                .onSuccess { res ->
                    _uiState.update { it.copy(routeTrace = res, tracingRoute = false) }
                }
                .onFailure { err ->
                    _uiState.update { it.copy(tracingRoute = false) }
                    showToast("分流诊断失败: ${err.message ?: "请检查输入"}")
                }
        }
    }

    fun clearRouteTrace() {
        _uiState.update { it.copy(routeTrace = null) }
    }

    fun saveAndLoginTailscale(
        hostname: String,
        controlUrl: String,
        authKey: String?,
        acceptRoutes: Boolean,
        acceptDns: Boolean,
        defaultUpstream: String,
    ) {
        val c = client ?: run {
            showToast("本地核心尚未就绪")
            return
        }
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = true) }
            showToast("正在保存配置并获取认证链接…")
            runCatching {
                val updated = c.updateTailscale(
                    enabled = true,
                    hostname = hostname,
                    controlUrl = controlUrl,
                    authKey = authKey,
                    acceptRoutes = acceptRoutes,
                    acceptDns = acceptDns,
                    defaultUpstream = defaultUpstream,
                )
                DaemonController.setHasConnectableConfig(updated.hasActiveProfile || updated.tailscale.enabled)
                _uiState.update { it.copy(status = updated, daemonReady = true) }
                c.loginTailscale()
            }
                .onSuccess { resp ->
                    DaemonController.setHasConnectableConfig(resp.hasActiveProfile || resp.tailscale.enabled)
                    _uiState.update { it.copy(status = resp, daemonReady = true) }
                    val ts = resp.tailscale
                    when {
                        ts.authUrl.isNotBlank() -> showToast("已获取认证链接，可打开浏览器或复制链接")
                        ts.displayError.isNotBlank() -> showToast("获取认证链接失败: ${ts.displayError}")
                        ts.state == "connected" -> showToast("Tailscale 已连接")
                        ts.state == "needs_approval" -> showToast("已提交认证，等待后台审批")
                        else -> showToast("已发起认证请求，等待控制面返回…")
                    }
                    refreshAll()
                }
                .onFailure { err ->
                    showToast("获取认证链接失败: ${err.message ?: "请检查控制面地址与网络"}")
                }
            _uiState.update { it.copy(busyAction = false) }
        }
    }

    fun updateTailscale(
        enabled: Boolean,
        hostname: String,
        controlUrl: String,
        authKey: String?,
        acceptRoutes: Boolean,
        acceptDns: Boolean,
        defaultUpstream: String,
    ) = runAction("Tailscale 配置已应用") { c ->
        val resp = c.updateTailscale(enabled, hostname, controlUrl, authKey, acceptRoutes, acceptDns, defaultUpstream)
        DaemonController.setHasConnectableConfig(resp.hasActiveProfile || resp.tailscale.enabled)
        _uiState.update { it.copy(status = resp, daemonReady = true) }
    }

    fun loginTailscale() {
        val c = client ?: run {
            showToast("本地核心尚未就绪")
            return
        }
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = true) }
            showToast("正在获取认证链接…")
            runCatching { c.loginTailscale() }
                .onSuccess { resp ->
                    DaemonController.setHasConnectableConfig(resp.hasActiveProfile || resp.tailscale.enabled)
                    _uiState.update { it.copy(status = resp, daemonReady = true) }
                    val ts = resp.tailscale
                    when {
                        ts.authUrl.isNotBlank() -> showToast("已获取认证链接，可打开浏览器或复制链接")
                        ts.displayError.isNotBlank() -> showToast("获取认证链接失败: ${ts.displayError}")
                        ts.state == "connected" -> showToast("Tailscale 已连接")
                        ts.state == "needs_approval" -> showToast("已提交认证，等待后台审批")
                        else -> showToast("已发起认证请求，等待控制面返回…")
                    }
                    refreshAll()
                }
                .onFailure { err ->
                    showToast("获取认证链接失败: ${err.message ?: "请检查控制面地址与网络"}")
                }
            _uiState.update { it.copy(busyAction = false) }
        }
    }

    fun logoutTailscale() = runAction("已退出 Tailscale") { c ->
        val resp = c.logoutTailscale()
        _uiState.update { it.copy(status = resp, daemonReady = true) }
    }

    fun setTailscaleExitNode(node: String) = runAction("Exit Node 已更新") { c ->
        val resp = c.setTailscaleExitNode(node)
        _uiState.update { it.copy(status = resp, daemonReady = true) }
    }

    fun pingPeer(addr: String) {
        val c = client ?: return
        viewModelScope.launch {
            runCatching { c.pingTailscalePeer(addr) }
                .onSuccess { res ->
                    _uiState.update { it.copy(lastPing = res) }
                    val via = res.via.ifBlank { res.path }.ifBlank { "ok" }
                    val msg = if (res.ok) "${res.target}: ${"%.1f".format(res.latencyMs)} ms ($via)" else "Ping 失败: ${res.error.ifBlank { "无响应" }}"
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
        if (_uiState.value.update.checking) return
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
                    val prevPath = it.update.downloadedApkPath
                    val keepCached = if (info != null && !prevPath.isNullOrBlank()) {
                        val f = File(prevPath)
                        f.isFile && f.name == info.apkName && (info.apkSizeBytes <= 0L || f.length() == info.apkSizeBytes)
                    } else {
                        false
                    }
                    it.copy(
                        update = it.update.copy(
                            checking = false,
                            checkedOnce = true,
                            upToDate = info == null,
                            available = info,
                            downloadedApkPath = if (keepCached) prevPath else null,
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

    fun downloadAndInstallUpdate(onReadyToInstall: (File) -> Unit) {
        val upd = _uiState.value.update
        val avail = upd.available ?: return
        if (upd.downloading) return

        val appCtx = getApplication<Application>()
        val st = _uiState.value.status
        val proxyPort = st.settings.mixedPort.takeIf { st.running && it > 0 }

        viewModelScope.launch {
            _uiState.update {
                it.copy(
                    update = it.update.copy(
                        downloading = true,
                        downloadProgress = 0f,
                        error = null,
                    )
                )
            }
            runCatching {
                val cached = upd.downloadedApkPath?.let(::File)?.takeIf { f ->
                    f.isFile && f.name == avail.apkName &&
                        (avail.apkSizeBytes <= 0L || f.length() == avail.apkSizeBytes)
                }
                cached ?: AppUpdater.downloadUpdateApk(
                    info = avail,
                    cacheDir = appCtx.cacheDir,
                    proxyPort = proxyPort,
                    onProgress = { progress ->
                        _uiState.update { cur ->
                            if (!cur.update.downloading) cur
                            else cur.copy(update = cur.update.copy(downloadProgress = progress))
                        }
                    },
                )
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
                // Tear down our own VpnService BEFORE handing the APK to Android / MIUI / ColorOS
                // PackageInstaller so install-time cloud security checks and PackageManager app-freezing
                // never deadlock over Egresscope's tun0.
                if (DaemonController.vpnActive.value || DaemonController.vpnBusy.value) {
                    showToast("正在断开 VPN 以进行安装…")
                    runCatching { EgresscopeVpnService.stop(appCtx) }
                    var waitedMs = 0
                    while ((DaemonController.vpnActive.value || DaemonController.vpnBusy.value) && waitedMs < 2000) {
                        delay(80)
                        waitedMs += 80
                    }
                    delay(250)
                }
                withContext(Dispatchers.Main) {
                    onReadyToInstall(apkFile)
                }
            }.onFailure { err ->
                val msg = err.message ?: "下载更新失败"
                _uiState.update {
                    it.copy(
                        update = it.update.copy(
                            downloading = false,
                            downloadProgress = null,
                            error = msg,
                        )
                    )
                }
                showToast("下载更新失败: $msg")
            }
        }
    }

    fun setProxyEnabled(enabled: Boolean, onRestartVpnIfActive: (() -> Unit)? = null) = runAction(
        if (enabled) "已开启网络代理" else "已切换为仅 Tailscale 组网"
    ) { client ->
        client.updateSettings(mapOf("proxyEnabled" to JsonPrimitive(enabled)))
        if (_uiState.value.vpnActive) {
            onRestartVpnIfActive?.invoke()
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
