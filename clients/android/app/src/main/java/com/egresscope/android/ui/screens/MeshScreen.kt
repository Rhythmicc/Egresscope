package com.egresscope.android.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExposedDropdownMenuBox
import androidx.compose.material3.ExposedDropdownMenuDefaults
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.data.ProxyNode
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BePrimaryButton
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.components.BeSegmentedBar
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.theme.LocalBeColors

internal fun normalizeTailscaleUpstream(raw: String): String {
    val trimmed = raw.trim()
    return if (trimmed.isEmpty() || trimmed.equals("DIRECT", ignoreCase = true)) "" else trimmed
}

internal fun buildTailscaleUpstreamOptions(
    proxies: Map<String, ProxyNode>,
    current: String,
): List<Pair<String, String>> {
    val opts = mutableListOf("" to "直连 (DIRECT)")
    val seen = mutableSetOf("", "DIRECT", "direct", "GLOBAL", "Tailscale", "🌐 Tailscale")
    val preferred = listOf("🚀 节点选择", "🔧 手动切换")
    for (name in preferred) {
        if (seen.add(name)) {
            opts.add(name to name)
        }
    }
    proxies.values
        .filter { it.type == "Selector" && !it.name.startsWith("🛑") && !it.name.startsWith("🍃") }
        .sortedBy { it.name }
        .forEach { group ->
            if (seen.add(group.name)) {
                opts.add(group.name to group.name)
            }
        }
    val normalizedCurrent = normalizeTailscaleUpstream(current)
    if (normalizedCurrent.isNotEmpty() && seen.add(normalizedCurrent)) {
        opts.add(normalizedCurrent to normalizedCurrent)
    }
    return opts
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MeshScreen(
    state: EgresscopeUiState,
    onUpdateTailscale: (
        enabled: Boolean,
        hostname: String,
        controlUrl: String,
        authKey: String?,
        acceptRoutes: Boolean,
        acceptDns: Boolean,
        defaultUpstream: String,
    ) -> Unit,
    onLoginTailscale: () -> Unit,
    onSaveAndLoginTailscale: (
        hostname: String,
        controlUrl: String,
        authKey: String?,
        acceptRoutes: Boolean,
        acceptDns: Boolean,
        defaultUpstream: String,
    ) -> Unit = { _, _, _, _, _, _ -> onLoginTailscale() },
    onLogoutTailscale: () -> Unit,
    onOpenUrl: (String) -> Unit,
    onSetExitNode: (String) -> Unit,
    onPingPeer: (String) -> Unit,
    onCopyToast: (String) -> Unit,
) {
    val c = LocalBeColors.current
    val clipboard = LocalClipboardManager.current
    val ts = state.status.tailscale
    val tsCfg = state.status.settings.tailscale

    var hostname by remember { mutableStateOf(tsCfg.hostname) }
    var serverMode by remember { mutableStateOf(if (tsCfg.controlUrl.isNotBlank()) "headscale" else "official") }
    var controlUrl by remember { mutableStateOf(tsCfg.controlUrl) }
    var authKey by remember { mutableStateOf("") }
    var acceptRoutes by remember { mutableStateOf(tsCfg.acceptRoutes) }
    var acceptDns by remember { mutableStateOf(tsCfg.acceptDns) }
    var defaultUpstream by remember { mutableStateOf(normalizeTailscaleUpstream(tsCfg.defaultUpstream)) }
    var upstreamExpanded by remember { mutableStateOf(false) }

    LaunchedEffect(tsCfg.hostname, tsCfg.controlUrl, tsCfg.acceptRoutes, tsCfg.acceptDns, tsCfg.defaultUpstream) {
        hostname = tsCfg.hostname
        controlUrl = tsCfg.controlUrl
        serverMode = if (tsCfg.controlUrl.isNotBlank()) "headscale" else "official"
        acceptRoutes = tsCfg.acceptRoutes
        acceptDns = tsCfg.acceptDns
        defaultUpstream = normalizeTailscaleUpstream(tsCfg.defaultUpstream)
    }

    val effectiveControlUrl = if (serverMode == "headscale") controlUrl.trim() else ""

    fun validateAndLogin() {
        if (serverMode == "headscale" && effectiveControlUrl.isBlank()) {
            onCopyToast("请先填写自建 Headscale 地址")
            return
        }
        onSaveAndLoginTailscale(
            hostname.trim(),
            effectiveControlUrl,
            authKey.trim().ifBlank { null },
            acceptRoutes,
            acceptDns,
            defaultUpstream,
        )
        authKey = ""
    }

    val upstreamOptions = remember(state.proxies, defaultUpstream) {
        buildTailscaleUpstreamOptions(state.proxies, defaultUpstream)
    }
    val selectedUpstreamLabel = upstreamOptions.firstOrNull { it.first == defaultUpstream }?.second
        ?: defaultUpstream.ifBlank { "直连 (DIRECT)" }

    val statusColor = when (ts.state) {
        "connected" -> c.green
        "needs_login", "needs_approval", "starting", "connecting" -> c.orange
        "error" -> c.red
        else -> c.secondaryText
    }
    val statusText = when (ts.state) {
        "connected" -> "已连接"
        "needs_login" -> "等待认证"
        "needs_approval" -> "等待审批"
        "starting", "connecting" -> "连接中"
        "error" -> "连接异常"
        else -> "未开启"
    }
    val isFetchingLogin = ts.loginState == "fetching" || state.busyAction

    Column(
        modifier = Modifier
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        // Hero Built-in Tailscale Card
        BeCard {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text("内置 Tailscale", color = c.primaryText, fontSize = 16.sp, fontWeight = FontWeight.Bold)
                        BeStatusPill(label = statusText, tone = statusColor, showDot = true)
                    }
                    Spacer(Modifier.height(4.dp))
                    Text(
                        text = if (ts.tailscaleIp.isNotBlank()) "${ts.tailscaleIp}${if (ts.selfDisplayName.isNotBlank()) " · ${ts.selfDisplayName}" else ""}" else "单 VPN 隧道同时承载代理分流与 Tailscale / Headscale 私有内网",
                        color = c.secondaryText,
                        fontSize = 12.sp,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                Switch(
                    checked = tsCfg.enabled,
                    onCheckedChange = { checked ->
                        if (checked && serverMode == "headscale" && effectiveControlUrl.isBlank()) {
                            onCopyToast("请先填写自建 Headscale 地址")
                            return@Switch
                        }
                        onUpdateTailscale(
                            checked,
                            hostname.trim(),
                            effectiveControlUrl,
                            authKey.trim().ifBlank { null },
                            acceptRoutes,
                            acceptDns,
                            defaultUpstream,
                        )
                    },
                )
            }

            Spacer(Modifier.height(8.dp))
            BeSegmentedBar(
                options = listOf("official" to "官方 Tailscale", "headscale" to "自建 Headscale"),
                selectedKey = serverMode,
                onSelect = { serverMode = it },
            )
            if (serverMode == "headscale") {
                Spacer(Modifier.height(6.dp))
                OutlinedTextField(
                    value = controlUrl,
                    onValueChange = { controlUrl = it },
                    label = { Text("Headscale 地址") },
                    placeholder = { Text("https://headscale.example.com") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }

            if (ts.authUrl.isNotBlank()) {
                Spacer(Modifier.height(10.dp))
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(8.dp))
                        .background(c.surfaceInset)
                        .border(1.dp, c.border, RoundedCornerShape(8.dp))
                        .clickable {
                            clipboard.setText(AnnotatedString(ts.authUrl))
                            onCopyToast("已复制认证链接")
                        }
                        .padding(horizontal = 10.dp, vertical = 8.dp),
                ) {
                    Text(
                        text = ts.authUrl,
                        color = c.primaryText,
                        fontSize = 11.5.sp,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 3,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                Spacer(Modifier.height(8.dp))
                BePrimaryButton(
                    text = "在浏览器中完成登录 / 授权",
                    onClick = { onOpenUrl(ts.authUrl) },
                    modifier = Modifier.fillMaxWidth(),
                )
                Spacer(Modifier.height(6.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    BeSecondaryButton(
                        text = "复制链接",
                        onClick = {
                            clipboard.setText(AnnotatedString(ts.authUrl))
                            onCopyToast("已复制认证链接")
                        },
                        modifier = Modifier.weight(1f),
                    )
                    BeSecondaryButton(
                        text = if (isFetchingLogin) "刷新中…" else "刷新链接",
                        enabled = !isFetchingLogin,
                        onClick = ::validateAndLogin,
                        modifier = Modifier.weight(1f),
                    )
                }
            } else if (ts.state == "needs_approval") {
                Spacer(Modifier.height(10.dp))
                Text(
                    text = "设备已提交认证请求，请在 Headscale / Tailscale 管理后台批准后自动上线。",
                    color = c.orange,
                    fontSize = 12.sp,
                )
            } else if (tsCfg.enabled && ts.state == "needs_login") {
                Spacer(Modifier.height(10.dp))
                BePrimaryButton(
                    text = if (isFetchingLogin) "正在获取认证链接…" else "获取认证链接",
                    enabled = !isFetchingLogin,
                    onClick = ::validateAndLogin,
                    modifier = Modifier.fillMaxWidth(),
                )
            }

            if (ts.displayError.isNotBlank()) {
                Spacer(Modifier.height(8.dp))
                Text(text = ts.displayError, color = c.red, fontSize = 12.sp)
            }

            if (ts.state == "connected") {
                Spacer(Modifier.height(10.dp))
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (ts.tailscaleIp.isNotBlank()) {
                        BeSecondaryButton(
                            text = "复制本机 IP",
                            onClick = {
                                clipboard.setText(AnnotatedString(ts.tailscaleIp))
                                onCopyToast("已复制 ${ts.tailscaleIp}")
                            },
                        )
                    }
                    BeSecondaryButton(
                        text = "退出登录",
                        destructive = true,
                        onClick = onLogoutTailscale,
                    )
                }
            }
        }

        // Peer Devices Card
        if (ts.peers.isNotEmpty()) {
            BeCard {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("Tailnet 设备", color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
                    Text("${ts.onlineCount} 在线 · ${ts.peers.size} 总计", color = c.secondaryText, fontSize = 12.sp)
                }
                Spacer(Modifier.height(8.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ts.peers.forEach { peer ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable {
                                    val copyTarget = peer.dnsName.ifBlank { peer.ip }
                                    clipboard.setText(AnnotatedString(copyTarget))
                                    onCopyToast("已复制 $copyTarget")
                                }
                                .padding(vertical = 4.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Row(
                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Text(
                                        text = peer.name,
                                        color = c.primaryText,
                                        fontSize = 14.sp,
                                        fontWeight = FontWeight.Medium,
                                    )
                                    BeStatusPill(
                                        label = if (peer.online) "在线" else "离线",
                                        tone = if (peer.online) c.green else c.secondaryText,
                                    )
                                }
                                Text(
                                    text = "${peer.ip}${if (peer.dnsName.isNotBlank()) " · ${peer.dnsName}" else ""}",
                                    color = c.secondaryText,
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                if (peer.exitOption) {
                                    val activeExit = peer.isExitNode || ts.exitNode == peer.id || (peer.ip.isNotBlank() && ts.exitNode == peer.ip)
                                    BeSecondaryButton(
                                        text = if (activeExit) "取消出口" else "设为出口",
                                        onClick = { onSetExitNode(if (activeExit) "" else peer.id.ifBlank { peer.ip }) },
                                    )
                                }
                                if (peer.online && peer.ip.isNotBlank()) {
                                    BeSecondaryButton(text = "Ping", onClick = { onPingPeer(peer.ip) })
                                }
                            }
                        }
                    }
                }
            }
        }

        // Configuration Form (supports Official Tailscale & Self-Hosted Headscale)
        BeCard {
            Text("节点与上游设置", color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
            Spacer(Modifier.height(10.dp))
            OutlinedTextField(
                value = hostname,
                onValueChange = { hostname = it },
                label = { Text("节点名称（Hostname）") },
                placeholder = { Text("egresscope-android") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )
            Spacer(Modifier.height(8.dp))
            OutlinedTextField(
                value = authKey,
                onValueChange = { authKey = it },
                label = { Text(if (tsCfg.authKeyConfigured) "Pre-Auth Key（已保存，留空保持）" else "Pre-Auth Key（可选，留空走浏览器登录）") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )
            Spacer(Modifier.height(8.dp))
            ExposedDropdownMenuBox(
                expanded = upstreamExpanded,
                onExpandedChange = { upstreamExpanded = it },
            ) {
                OutlinedTextField(
                    value = selectedUpstreamLabel,
                    onValueChange = {},
                    readOnly = true,
                    label = { Text("上游代理") },
                    trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(expanded = upstreamExpanded) },
                    modifier = Modifier
                        .menuAnchor()
                        .fillMaxWidth(),
                )
                ExposedDropdownMenu(
                    expanded = upstreamExpanded,
                    onDismissRequest = { upstreamExpanded = false },
                ) {
                    upstreamOptions.forEach { (value, label) ->
                        DropdownMenuItem(
                            text = { Text(label) },
                            onClick = {
                                defaultUpstream = value
                                upstreamExpanded = false
                            },
                        )
                    }
                }
            }
            Spacer(Modifier.height(8.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("接收子网路由（Accept Routes）", color = c.primaryText, fontSize = 13.sp)
                Switch(checked = acceptRoutes, onCheckedChange = { acceptRoutes = it })
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("启用 MagicDNS", color = c.primaryText, fontSize = 13.sp)
                Switch(checked = acceptDns, onCheckedChange = { acceptDns = it })
            }
            Spacer(Modifier.height(10.dp))
            BePrimaryButton(
                text = "保存并应用",
                onClick = {
                    if (serverMode == "headscale" && effectiveControlUrl.isBlank()) {
                        onCopyToast("请先填写自建 Headscale 地址")
                        return@BePrimaryButton
                    }
                    onUpdateTailscale(
                        tsCfg.enabled,
                        hostname.trim(),
                        effectiveControlUrl,
                        authKey.trim().ifBlank { null },
                        acceptRoutes,
                        acceptDns,
                        defaultUpstream,
                    )
                    authKey = ""
                },
                modifier = Modifier.fillMaxWidth(),
            )
        }
    }
}
