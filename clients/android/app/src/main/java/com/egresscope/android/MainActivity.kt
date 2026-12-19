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
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.AccountTree
import androidx.compose.material.icons.rounded.Dashboard
import androidx.compose.material.icons.rounded.Hub
import androidx.compose.material.icons.rounded.Layers
import androidx.compose.material.icons.rounded.Rule
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.NavigationBarItemDefaults
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.egresscope.android.service.EgresscopeVpnService
import com.egresscope.android.ui.EgresscopeViewModel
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

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun EgresscopeRoot(vm: EgresscopeViewModel) {
    val context = LocalContext.current
    val c = LocalBeColors.current
    val state by vm.uiState.collectAsStateWithLifecycle()

    var currentTab by remember { mutableStateOf(MainTab.Overview) }
    var subPage by remember { mutableStateOf<SubPage?>(null) }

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
            TopAppBar(
                colors = TopAppBarDefaults.topAppBarColors(
                    containerColor = c.background,
                    titleContentColor = c.primaryText,
                ),
                title = {
                    Text(
                        text = subPage?.title ?: "Egresscope · ${currentTab.title}",
                        fontSize = 18.sp,
                        fontWeight = FontWeight.Bold,
                    )
                },
                navigationIcon = {
                    if (subPage != null) {
                        IconButton(onClick = { subPage = null }) {
                            Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = "返回", tint = c.primaryText)
                        }
                    }
                },
            )
        },
        bottomBar = {
            if (subPage == null) {
                NavigationBar(containerColor = c.surface) {
                    val items = listOf(
                        MainTab.Overview to Icons.Rounded.Dashboard,
                        MainTab.Nodes to Icons.Rounded.AccountTree,
                        MainTab.Profiles to Icons.Rounded.Layers,
                        MainTab.Rules to Icons.Rounded.Rule,
                        MainTab.Mesh to Icons.Rounded.Hub,
                    )
                    items.forEach { (tab, icon) ->
                        NavigationBarItem(
                            selected = currentTab == tab,
                            onClick = { currentTab = tab },
                            icon = { Icon(icon, contentDescription = tab.title) },
                            label = { Text(tab.title, fontSize = 11.sp) },
                            colors = NavigationBarItemDefaults.colors(
                                indicatorColor = c.accent.copy(alpha = 0.16f),
                                selectedIconColor = c.accent,
                                selectedTextColor = c.accent,
                                unselectedIconColor = c.secondaryText,
                                unselectedTextColor = c.secondaryText,
                            ),
                        )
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
                        onOpenUrl = { url ->
                            runCatching {
                                context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
                            }.onFailure { vm.showToast("无法打开浏览器: ${it.message}") }
                        },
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
                        .padding(16.dp),
                    shape = RoundedCornerShape(10.dp),
                    color = if (c.isDark) Color(0xFF232732) else Color(0xFF111827),
                    shadowElevation = 4.dp,
                ) {
                    Text(
                        text = toast,
                        color = Color.White,
                        fontSize = 12.sp,
                        modifier = Modifier.padding(horizontal = 14.dp, vertical = 9.dp),
                    )
                }
            }
        }
    }
}
