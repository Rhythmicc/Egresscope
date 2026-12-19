package com.egresscope.android.ui.screens

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BePrimaryButton
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.theme.LocalBeColors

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
    var controlUrl by remember { mutableStateOf(tsCfg.controlUrl) }
    var authKey by remember { mutableStateOf("") }
    var acceptRoutes by remember { mutableStateOf(tsCfg.acceptRoutes) }
    var acceptDns by remember { mutableStateOf(tsCfg.acceptDns) }
    var defaultUpstream by remember { mutableStateOf(tsCfg.defaultUpstream.ifBlank { "DIRECT" }) }

    LaunchedEffect(tsCfg) {
        if (hostname.isBlank() && tsCfg.hostname.isNotBlank()) hostname = tsCfg.hostname
        if (controlUrl.isBlank() && tsCfg.controlUrl.isNotBlank()) controlUrl = tsCfg.controlUrl
        acceptRoutes = tsCfg.acceptRoutes
        acceptDns = tsCfg.acceptDns
        defaultUpstream = tsCfg.defaultUpstream.ifBlank { "DIRECT" }
    }

    val statusColor = when (ts.state) {
        "connected" -> c.green
        "needs_login", "starting", "connecting" -> c.orange
        "error" -> c.red
        else -> c.secondaryText
    }
    val statusText = when (ts.state) {
        "connected" -> "已连接"
        "needs_login" -> "等待认证"
        "starting", "connecting" -> "连接中"
        "error" -> "连接异常"
        else -> "未开启"
    }

    Column(
        modifier = Modifier
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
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
                        text = if (ts.tailscaleIp.isNotBlank()) "${ts.tailscaleIp} · ${ts.tailscaleDns.ifBlank { ts.selfName }}" else "单 VPN 隧道同时承载代理分流与 Tailscale / Headscale 私有内网",
                        color = c.secondaryText,
                        fontSize = 12.sp,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                Switch(
                    checked = tsCfg.enabled,
                    onCheckedChange = { checked ->
                        onUpdateTailscale(
                            checked,
                            hostname.trim(),
                            controlUrl.trim(),
                            authKey.trim().ifBlank { null },
                            acceptRoutes,
                            acceptDns,
                            defaultUpstream,
                        )
                    },
                )
            }

            if (ts.loginUrl.isNotBlank()) {
                Spacer(Modifier.height(10.dp))
                BePrimaryButton(
                    text = "在浏览器中完成登录 / 授权",
                    onClick = { onOpenUrl(ts.loginUrl) },
                    modifier = Modifier.fillMaxWidth(),
                )
            } else if (tsCfg.enabled && ts.state == "needs_login") {
                Spacer(Modifier.height(10.dp))
                BePrimaryButton(
                    text = "获取认证链接",
                    onClick = onLoginTailscale,
                    modifier = Modifier.fillMaxWidth(),
                )
            }

            if (ts.lastError.isNotBlank()) {
                Spacer(Modifier.height(8.dp))
                Text(text = ts.lastError, color = c.red, fontSize = 12.sp)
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
                    Text("${ts.onlineCount} 在线 · ${ts.peerCount} 总计", color = c.secondaryText, fontSize = 12.sp)
                }
                Spacer(Modifier.height(8.dp))
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    ts.peers.filter { !it.isSelf }.forEach { peer ->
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
                                if (peer.exitNodeOption) {
                                    val activeExit = ts.exitNode == peer.ip || ts.exitNode == peer.name
                                    BeSecondaryButton(
                                        text = if (activeExit) "取消出口" else "设为出口",
                                        onClick = { onSetExitNode(if (activeExit) "" else peer.ip) },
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
            Text("节点与自建服务器设置（Headscale / Tailscale）", color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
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
                value = controlUrl,
                onValueChange = { controlUrl = it },
                label = { Text("控制面地址（留空使用官方 Tailscale）") },
                placeholder = { Text("https://headscale.example.com") },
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
                    onUpdateTailscale(
                        tsCfg.enabled,
                        hostname.trim(),
                        controlUrl.trim(),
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
