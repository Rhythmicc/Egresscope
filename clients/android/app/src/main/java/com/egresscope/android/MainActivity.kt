package com.egresscope.android

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.viewModels
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.AccountTree
import androidx.compose.material.icons.rounded.Dashboard
import androidx.compose.material.icons.rounded.Hub
import androidx.compose.material.icons.rounded.Layers
import androidx.compose.material.icons.rounded.Rule
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.egresscope.android.service.EgresscopeVpnService
import com.egresscope.android.ui.EgresscopeViewModel
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.components.formatBytes
import com.egresscope.android.ui.screens.ConnectionsScreen
import com.egresscope.android.ui.screens.LogsScreen
import com.egresscope.android.ui.screens.MeshScreen
import com.egresscope.android.ui.screens.NodesScreen
import com.egresscope.android.ui.screens.OverviewScreen
import com.egresscope.android.ui.screens.ProfilesScreen
import com.egresscope.android.ui.screens.RulesScreen
import com.egresscope.android.ui.screens.SettingsScreen
import com.egresscope.android.ui.theme.EgresscopeTheme
import com.egresscope.android.ui.theme.LocalBeColors

private enum class MainTab(val title: String) {
    Overview("概览"),
    Nodes("节点"),
    Profiles("订阅"),
    Rules("规则"),
    Mesh("组网"),
}

private enum class SubPage(val title: String) {
    Connections("实时连接"),
    Logs("运行日志"),
    Settings("设置"),
}

class MainActivity : ComponentActivity() {
    private val vm: EgresscopeViewModel by viewModels()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setContent {
            EgresscopeTheme {
                EgresscopeRoot(vm = vm)
            }
        }
    }
}

@Composable
private fun EgresscopeRoot(vm: EgresscopeViewModel) {
    val context = LocalContext.current
    val c = LocalBeColors.current
    val state by vm.uiState.collectAsStateWithLifecycle()

    var currentTab by remember { mutableStateOf(MainTab.Overview) }
    var subPage by remember { mutableStateOf<SubPage?>(null) }
    var showUpdateDialog by remember { mutableStateOf(false) }

    val openBrowserUrl: (String) -> Unit = { url ->
        runCatching {
            context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
        }.onFailure { vm.showToast("无法打开浏览器: ${it.message}") }
    }

    val vpnPermissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { result ->
        if (result.resultCode == Activity.RESULT_OK) {
            EgresscopeVpnService.start(context)
        } else {
            vm.showToast("未授予 VPN 权限")
        }
    }

    val notificationLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { /* optional notification permission */ }

    LaunchedEffect(Unit) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            notificationLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
    }

    val yamlPickerLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.OpenDocument()
    ) { uri: Uri? ->
        if (uri != null) {
            runCatching {
                val text = context.contentResolver.openInputStream(uri)?.bufferedReader()?.use { it.readText() }.orEmpty()
                val name = uri.lastPathSegment?.substringAfterLast('/')?.removeSuffix(".yaml")?.removeSuffix(".yml")
                    ?.ifBlank { "本地配置" } ?: "本地配置"
                if (text.isNotBlank()) {
                    vm.addLocalYaml(name, text)
                } else {
                    vm.showToast("选中的配置文件为空")
                }
            }.onFailure {
                vm.showToast("读取配置文件失败: ${it.message}")
            }
        }
    }

    fun toggleVpn() {
        if (state.vpnActive) {
            EgresscopeVpnService.stop(context)
            return
        }
        if (state.status.activeProfile == null && !state.status.tailscale.enabled) {
            currentTab = MainTab.Profiles
            vm.showToast("请先导入订阅后再连接")
            return
        }
        val prepareIntent = VpnService.prepare(context)
        if (prepareIntent != null) {
            vpnPermissionLauncher.launch(prepareIntent)
        } else {
            EgresscopeVpnService.start(context)
        }
    }

    Scaffold(
        containerColor = c.background,
        topBar = {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.background)
                    .statusBarsPadding(),
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(44.dp)
                        .padding(horizontal = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
                        if (subPage != null) {
                            IconButton(
                                onClick = { subPage = null },
                                modifier = Modifier.size(32.dp),
                            ) {
                                Icon(
                                    Icons.AutoMirrored.Rounded.ArrowBack,
                                    contentDescription = "返回",
                                    tint = c.primaryText,
                                    modifier = Modifier.size(20.dp),
                                )
                            }
                            Spacer(Modifier.width(4.dp))
                        }
                        Text(
                            text = subPage?.title ?: "Egresscope · ${currentTab.title}",
                            color = c.primaryText,
                            fontSize = 16.sp,
                            fontWeight = FontWeight.Bold,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    state.update.available?.let { avail ->
                        BeStatusPill(
                            label = "新版本 v${avail.versionName}",
                            tone = c.accent,
                            showDot = true,
                            modifier = Modifier.clickable { showUpdateDialog = true },
                        )
                    }
                }
            }
        },
        bottomBar = {
            if (subPage == null) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(c.surface)
                        .navigationBarsPadding(),
                ) {
                    HorizontalDivider(thickness = 1.dp, color = c.border)
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(54.dp)
                            .padding(horizontal = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        val items = listOf(
                            MainTab.Overview to Icons.Rounded.Dashboard,
                            MainTab.Nodes to Icons.Rounded.AccountTree,
                            MainTab.Profiles to Icons.Rounded.Layers,
                            MainTab.Rules to Icons.Rounded.Rule,
                            MainTab.Mesh to Icons.Rounded.Hub,
                        )
                        items.forEach { (tab, icon) ->
                            val selected = currentTab == tab
                            val tint = if (selected) c.accent else c.secondaryText
                            Column(
                                modifier = Modifier
                                    .weight(1f)
                                    .clickable(
                                        interactionSource = remember { MutableInteractionSource() },
                                        indication = null,
                                    ) { currentTab = tab }
                                    .padding(vertical = 4.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.Center,
                            ) {
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(if (selected) c.accent.copy(alpha = 0.16f) else Color.Transparent)
                                        .padding(horizontal = 14.dp, vertical = 3.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Icon(
                                        imageVector = icon,
                                        contentDescription = tab.title,
                                        tint = tint,
                                        modifier = Modifier.size(19.dp),
                                    )
                                }
                                Spacer(Modifier.height(2.dp))
                                Text(
                                    text = tab.title,
                                    color = tint,
                                    fontSize = 10.sp,
                                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                    maxLines = 1,
                                )
                            }
                        }
                    }
                }
            }
        },
    ) { innerPadding ->
        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(c.background)
                .padding(innerPadding),
        ) {
            when (subPage) {
                SubPage.Connections -> ConnectionsScreen(
                    state = state,
                    onCloseConnection = vm::closeConnection,
                    onCloseAll = vm::closeAllConnections,
                    onQuickAddRule = { expr, note -> vm.addCustomRule(expr, "before", note) },
                )
                SubPage.Logs -> LogsScreen(state = state)
                SubPage.Settings -> SettingsScreen(
                    state = state,
                    onSaveSettings = vm::updateCoreSettings,
                    onUpdateGeoIP = vm::updateGeoIP,
                    onCheckUpdates = { vm.checkForUpdates(silent = false) },
                    onDownloadUpdate = vm::downloadUpdate,
                    onInstallUpdate = vm::installDownloadedUpdate,
                    onOpenUrl = openBrowserUrl,
                )
                null -> when (currentTab) {
                    MainTab.Overview -> OverviewScreen(
                        state = state,
                        onToggleVpn = ::toggleVpn,
                        onSelectMode = vm::setMode,
                        onRefreshDiagnostics = vm::refreshDiagnostics,
                        onOpenConnections = { subPage = SubPage.Connections },
                        onOpenLogs = { subPage = SubPage.Logs },
                        onOpenSettings = { subPage = SubPage.Settings },
                        onOpenMesh = { currentTab = MainTab.Mesh },
                        onOpenProfiles = { currentTab = MainTab.Profiles },
                    )
                    MainTab.Nodes -> NodesScreen(
                        state = state,
                        onSelectProxy = vm::selectProxy,
                        onTestGroupDelay = vm::testGroupDelay,
                    )
                    MainTab.Profiles -> ProfilesScreen(
                        state = state,
                        onAddSubscription = vm::addSubscription,
                        onImportLocalYaml = { yamlPickerLauncher.launch(arrayOf("*/*")) },
                        onEditProfile = vm::editProfile,
                        onRefreshProfile = vm::refreshProfile,
                        onActivateProfile = vm::activateProfile,
                        onDeleteProfile = vm::deleteProfile,
                    )
                    MainTab.Rules -> RulesScreen(
                        state = state,
                        onAddCustomRule = vm::addCustomRule,
                        onUpdateCustomRule = vm::updateCustomRule,
                        onDeleteCustomRule = vm::deleteCustomRule,
                        onMoveCustomRule = vm::moveCustomRule,
                        onSaveRuleSet = vm::saveRuleSet,
                        onDeleteRuleSet = vm::deleteRuleSet,
                        onMoveRuleSet = vm::moveRuleSet,
                        onRefreshRuleSets = vm::refreshRuleSets,
                        onResetRuleSets = vm::resetRuleSets,
                    )
                    MainTab.Mesh -> MeshScreen(
                        state = state,
                        onUpdateTailscale = vm::updateTailscale,
                        onLoginTailscale = vm::loginTailscale,
                        onLogoutTailscale = vm::logoutTailscale,
                        onOpenUrl = openBrowserUrl,
                        onSetExitNode = vm::setTailscaleExitNode,
                        onPingPeer = vm::pingPeer,
                        onCopyToast = vm::showToast,
                    )
                }
            }

            state.toastMessage?.let { toast ->
                Surface(
                    modifier = Modifier
                        .align(Alignment.BottomCenter)
                        .padding(12.dp),
                    shape = RoundedCornerShape(9.dp),
                    color = if (c.isDark) Color(0xFF232732) else Color(0xFF111827),
                    shadowElevation = 4.dp,
                ) {
                    Text(
                        text = toast,
                        color = Color.White,
                        fontSize = 11.5.sp,
                        modifier = Modifier.padding(horizontal = 12.dp, vertical = 7.dp),
                    )
                }
            }
        }
    }

    val avail = state.update.available
    if (showUpdateDialog && avail != null) {
        val upd = state.update
        AlertDialog(
            onDismissRequest = { if (!upd.downloading) showUpdateDialog = false },
            title = { Text("发现新版本 v${avail.versionName}", fontSize = 16.sp, fontWeight = FontWeight.Bold) },
            text = {
                Column(
                    modifier = Modifier.verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(
                        text = "${avail.apkName} · ${formatBytes(avail.apkSizeBytes)}",
                        color = c.secondaryText,
                        fontSize = 12.sp,
                    )
                    if (avail.releaseNotes.isNotBlank()) {
                        Text(
                            text = avail.releaseNotes.take(800),
                            color = c.primaryText,
                            fontSize = 12.sp,
                            lineHeight = 17.sp,
                        )
                    }
                    if (upd.downloading) {
                        LinearProgressIndicator(
                            progress = { upd.downloadProgress },
                            modifier = Modifier.fillMaxWidth(),
                            color = c.accent,
                        )
                        Text(
                            text = "下载中 ${formatBytes(upd.downloadedBytes)} / ${formatBytes(upd.totalBytes)} (${(upd.downloadProgress * 100).toInt()}%)",
                            color = c.secondaryText,
                            fontSize = 11.sp,
                        )
                    }
                    if (!upd.error.isNullOrBlank()) {
                        Text(text = upd.error, color = c.red, fontSize = 11.5.sp)
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = !upd.downloading,
                    onClick = {
                        if (upd.downloadedApkPath != null) {
                            vm.installDownloadedUpdate()
                        } else {
                            vm.downloadUpdate()
                        }
                    },
                ) {
                    Text(
                        when {
                            upd.downloading -> "下载中…"
                            upd.downloadedApkPath != null -> "立即安装"
                            else -> "下载并安装"
                        }
                    )
                }
            },
            dismissButton = {
                Row {
                    TextButton(onClick = { openBrowserUrl(avail.htmlUrl) }) {
                        Text("GitHub")
                    }
                    TextButton(
                        enabled = !upd.downloading,
                        onClick = { showUpdateDialog = false },
                    ) {
                        Text("稍后")
                    }
                }
            },
        )
    }
}
