package com.egresscope.android.ui.screens

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.AddCircleOutline
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.BuildConfig
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BePrimaryButton
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.components.BeSegmentedBar
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.components.QuickRuleHelper
import com.egresscope.android.ui.components.ReleaseNotesMarkdown
import com.egresscope.android.ui.components.formatBytes
import com.egresscope.android.ui.theme.LocalBeColors

@Composable
fun ConnectionsScreen(
    state: EgresscopeUiState,
    onCloseConnection: (String) -> Unit,
    onCloseAll: () -> Unit,
    onQuickAddRule: (content: String, note: String) -> Unit,
) {
    val c = LocalBeColors.current
    var filter by remember { mutableStateOf("") }
    val filtered = remember(state.connections, filter) {
        val q = filter.trim().lowercase()
        if (q.isEmpty()) state.connections
        else state.connections.filter { conn ->
            conn.metadata.host.lowercase().contains(q) ||
                conn.metadata.destinationIP.lowercase().contains(q) ||
                conn.chains.any { it.lowercase().contains(q) } ||
                conn.rule.lowercase().contains(q)
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 12.dp, vertical = 8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            OutlinedTextField(
                value = filter,
                onValueChange = { filter = it },
                placeholder = { Text("筛选域名 / IP / 节点 / 规则", fontSize = 12.sp) },
                singleLine = true,
                modifier = Modifier.weight(1f),
            )
            BeSecondaryButton(text = "全部断开", destructive = true, onClick = onCloseAll)
        }

        Spacer(Modifier.height(8.dp))

        if (filtered.isEmpty()) {
            BeCard {
                Text("暂无活跃连接", color = c.primaryText, fontSize = 13.sp, fontWeight = FontWeight.SemiBold)
            }
        } else {
            LazyColumn(
                verticalArrangement = Arrangement.spacedBy(6.dp),
                contentPadding = PaddingValues(bottom = 12.dp),
            ) {
                items(filtered, key = { it.id }) { conn ->
                    var menuExpanded by remember { mutableStateOf(false) }
                    val target = conn.metadata.host.ifBlank { conn.metadata.destinationIP }
                    val chainText = conn.chains.reversed().joinToString(" → ")

                    BeCard(padding = PaddingValues(horizontal = 10.dp, vertical = 8.dp)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = "$target:${conn.metadata.destinationPort}",
                                    color = c.primaryText,
                                    fontSize = 13.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    fontFamily = FontFamily.Monospace,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                Text(
                                    text = "${conn.metadata.network.uppercase()} · ${conn.rule} · $chainText",
                                    color = c.secondaryText,
                                    fontSize = 11.sp,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                Text(
                                    text = "↑ ${formatBytes(conn.upload)}  ↓ ${formatBytes(conn.download)}",
                                    color = c.secondaryText,
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                )
                            }
                            Row {
                                Box {
                                    IconButton(onClick = { menuExpanded = true }, modifier = Modifier.size(32.dp)) {
                                        Icon(Icons.Rounded.AddCircleOutline, contentDescription = "快捷加规则", tint = c.accent, modifier = Modifier.size(18.dp))
                                    }
                                    DropdownMenu(expanded = menuExpanded, onDismissRequest = { menuExpanded = false }) {
                                        listOf(
                                            "直连 (DIRECT)" to "DIRECT",
                                            "代理 (🚀 节点选择)" to "🚀 节点选择",
                                            "拦截 (REJECT)" to "REJECT",
                                        ).forEach { (label, policy) ->
                                            val expr = QuickRuleHelper.buildRuleExpression(conn.metadata.host, conn.metadata.destinationIP, policy)
                                            if (expr != null) {
                                                DropdownMenuItem(
                                                    text = { Text("$label · $expr", fontSize = 12.sp) },
                                                    onClick = {
                                                        menuExpanded = false
                                                        onQuickAddRule(expr, "连接页快捷添加")
                                                    },
                                                )
                                            }
                                        }
                                    }
                                }
                                IconButton(onClick = { onCloseConnection(conn.id) }, modifier = Modifier.size(32.dp)) {
                                    Icon(Icons.Rounded.Close, contentDescription = "断开", tint = c.secondaryText, modifier = Modifier.size(16.dp))
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
fun LogsScreen(state: EgresscopeUiState) {
    val c = LocalBeColors.current
    var query by remember { mutableStateOf("") }
    val filtered = remember(state.logs, query) {
        val q = query.trim().lowercase()
        if (q.isEmpty()) state.logs
        else state.logs.filter { it.message.lowercase().contains(q) || it.source.lowercase().contains(q) || it.level.lowercase().contains(q) }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 12.dp, vertical = 8.dp),
    ) {
        OutlinedTextField(
            value = query,
            onValueChange = { query = it },
            placeholder = { Text("过滤日志关键字 / 级别", fontSize = 12.sp) },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
        )
        Spacer(Modifier.height(8.dp))
        LazyColumn(
            verticalArrangement = Arrangement.spacedBy(5.dp),
            contentPadding = PaddingValues(bottom = 12.dp),
        ) {
            items(filtered, key = { it.seq }) { entry ->
                val tone = when (entry.level.lowercase()) {
                    "error" -> c.red
                    "warning", "warn" -> c.orange
                    else -> c.secondaryText
                }
                BeCard(padding = PaddingValues(horizontal = 10.dp, vertical = 7.dp)) {
                    Row(horizontalArrangement = Arrangement.spacedBy(5.dp), verticalAlignment = Alignment.CenterVertically) {
                        BeStatusPill(label = entry.source, tone = c.accent)
                        BeStatusPill(label = entry.level.uppercase(), tone = tone)
                    }
                    Spacer(Modifier.height(3.dp))
                    Text(
                        text = entry.message,
                        color = c.primaryText,
                        fontSize = 11.5.sp,
                        fontFamily = FontFamily.Monospace,
                    )
                }
            }
        }
    }
}

@Composable
fun SettingsScreen(
    state: EgresscopeUiState,
    onSaveSettings: (mixedPort: Int, allowLan: Boolean, tunStack: String, logLevel: String) -> Unit,
    onUpdateGeoIP: () -> Unit,
    onCheckUpdates: () -> Unit,
    onInstallUpdate: () -> Unit = {},
    onOpenUrl: (String) -> Unit,
) {
    val c = LocalBeColors.current
    val settings = state.status.settings
    val geo = state.status.geoip
    val upd = state.update

    var portText by remember(settings.mixedPort) { mutableStateOf(settings.mixedPort.toString()) }
    var allowLan by remember(settings.allowLan) { mutableStateOf(settings.allowLan) }
    var tunStack by remember(settings.tunStack) { mutableStateOf(settings.tunStack) }
    var logLevel by remember(settings.logLevel) { mutableStateOf(settings.logLevel) }

    Column(
        modifier = Modifier
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        BeCard {
            Text("内核与隧道配置", color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
            Spacer(Modifier.height(8.dp))
            OutlinedTextField(
                value = portText,
                onValueChange = { portText = it.filter { ch -> ch.isDigit() } },
                label = { Text("本地混合端口（Mixed Port）", fontSize = 12.sp) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )
            Spacer(Modifier.height(6.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("允许局域网连接（Allow LAN）", color = c.primaryText, fontSize = 12.5.sp)
                Switch(checked = allowLan, onCheckedChange = { allowLan = it })
            }
            Spacer(Modifier.height(4.dp))
            Text("TUN 协议栈", color = c.secondaryText, fontSize = 11.5.sp)
            Spacer(Modifier.height(4.dp))
            BeSegmentedBar(
                options = listOf("mixed" to "Mixed", "gvisor" to "gVisor", "system" to "System"),
                selectedKey = tunStack,
                onSelect = { tunStack = it },
            )
            Spacer(Modifier.height(8.dp))
            Text("日志级别", color = c.secondaryText, fontSize = 11.5.sp)
            Spacer(Modifier.height(4.dp))
            BeSegmentedBar(
                options = listOf("info" to "Info", "warning" to "Warn", "error" to "Error", "debug" to "Debug"),
                selectedKey = logLevel,
                onSelect = { logLevel = it },
            )
            Spacer(Modifier.height(8.dp))
            BePrimaryButton(
                text = "保存并应用",
                onClick = {
                    val p = portText.toIntOrNull()?.coerceIn(1, 65535) ?: 7890
                    onSaveSettings(p, allowLan, tunStack, logLevel)
                },
                modifier = Modifier.fillMaxWidth(),
            )
        }

        BeCard {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text("GeoIP 数据库", color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
                    Text(
                        text = if (geo.available) "${geo.fileName} · ${formatBytes(geo.size)}" else "未安装",
                        color = c.secondaryText,
                        fontSize = 11.5.sp,
                    )
                }
                BeSecondaryButton(text = "立即更新", onClick = onUpdateGeoIP)
            }
        }

        BeCard {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text("版本与更新", color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
                    Text(
                        text = "客户端 v${BuildConfig.VERSION_NAME} · Mihomo ${state.status.coreVersion.ifBlank { "v1.19.34" }} · GPL-3.0",
                        color = c.secondaryText,
                        fontSize = 11.sp,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                BeSecondaryButton(
                    text = if (upd.checking) "检查中…" else "检查更新",
                    enabled = !upd.checking && !upd.downloading,
                    onClick = onCheckUpdates,
                )
            }

            if (upd.upToDate && upd.available == null) {
                Spacer(Modifier.height(6.dp))
                BeStatusPill(label = "当前已是最新版本", tone = c.green, showDot = true)
            }

            upd.available?.let { avail ->
                val pct = upd.downloadProgress?.let { (it * 100f).toInt().coerceIn(0, 100) }
                val hasCachedApk = !upd.downloadedApkPath.isNullOrBlank()
                Spacer(Modifier.height(8.dp))
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    BeStatusPill(label = "新版本 v${avail.versionName}", tone = c.accent, showDot = true)
                    Text(
                        text = formatBytes(avail.apkSizeBytes),
                        color = c.secondaryText,
                        fontSize = 11.sp,
                    )
                }
                if (upd.downloading) {
                    Spacer(Modifier.height(6.dp))
                    if (upd.downloadProgress != null) {
                        LinearProgressIndicator(
                            progress = { upd.downloadProgress.coerceIn(0f, 1f) },
                            modifier = Modifier.fillMaxWidth(),
                            color = c.accent,
                            trackColor = c.surfaceInset,
                        )
                    } else {
                        LinearProgressIndicator(
                            modifier = Modifier.fillMaxWidth(),
                            color = c.accent,
                            trackColor = c.surfaceInset,
                        )
                    }
                    Spacer(Modifier.height(3.dp))
                    Text(
                        text = if (pct != null) "正在下载 ($pct%)，完成后自动断开 VPN 并安装…" else "正在下载更新包…",
                        color = c.secondaryText,
                        fontSize = 11.sp,
                    )
                }
                if (avail.releaseNotes.isNotBlank()) {
                    Spacer(Modifier.height(6.dp))
                    ReleaseNotesMarkdown(
                        markdown = avail.releaseNotes,
                        maxBlocks = 4,
                        compact = true,
                    )
                }
                Spacer(Modifier.height(8.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    BePrimaryButton(
                        text = when {
                            upd.downloading -> if (pct != null) "下载中 $pct%" else "下载中…"
                            hasCachedApk -> "立即安装"
                            else -> "下载并安装"
                        },
                        enabled = !upd.downloading,
                        onClick = onInstallUpdate,
                        modifier = Modifier.weight(1f),
                    )
                    BeSecondaryButton(
                        text = "浏览器下载",
                        enabled = !upd.downloading,
                        onClick = { onOpenUrl(avail.apkDownloadUrl) },
                    )
                }
            }

            if (!upd.error.isNullOrBlank()) {
                Spacer(Modifier.height(6.dp))
                Text(text = upd.error, color = c.red, fontSize = 11.5.sp)
            }
        }
    }
}
