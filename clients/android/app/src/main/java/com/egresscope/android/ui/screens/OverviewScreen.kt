package com.egresscope.android.ui.screens

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.data.TrafficSample
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BePrimaryButton
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.components.BeSegmentedBar
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.components.formatBytes
import com.egresscope.android.ui.components.formatSpeed
import com.egresscope.android.ui.theme.LocalBeColors

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun OverviewScreen(
    state: EgresscopeUiState,
    onToggleVpn: () -> Unit,
    onSelectMode: (String) -> Unit,
    onToggleProxyEnabled: (Boolean) -> Unit = {},
    onRefreshDiagnostics: () -> Unit,
    onOpenConnections: () -> Unit,
    onOpenLogs: () -> Unit,
    onOpenSettings: () -> Unit,
    onOpenMesh: () -> Unit,
    onOpenProfiles: () -> Unit,
) {
    val c = LocalBeColors.current
    val st = state.status
    val activeList = st.effectiveActiveProfiles
    val canConnect = state.vpnActive || st.hasActiveProfile || st.tailscale.enabled

    Column(
        modifier = Modifier
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        // Hero VPN & Status Card
        BeCard {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        BeStatusPill(
                            label = when {
                                state.vpnBusy -> "切换中…"
                                state.vpnActive -> "VPN 已连接"
                                !canConnect -> "未导入订阅"
                                st.running -> "待连接"
                                else -> "未连接"
                            },
                            tone = when {
                                state.vpnActive -> c.green
                                state.vpnBusy -> c.orange
                                else -> c.secondaryText
                            },
                            showDot = true,
                        )
                        if (st.tailscale.enabled) {
                            BeStatusPill(
                                label = if (st.tailscale.state == "connected") "Tailscale 在线" else "Tailscale",
                                tone = if (st.tailscale.state == "connected") c.green else c.orange,
                                modifier = Modifier.clickable { onOpenMesh() },
                            )
                        }
                    }
                    Spacer(Modifier.height(5.dp))
                    val headline = when {
                        !state.vpnActive && !canConnect -> "尚未导入订阅"
                        st.egress.ip.isNotBlank() -> st.egress.ip
                        state.vpnActive -> "隧道运行中"
                        else -> "点击开启全局分流"
                    }
                    Text(
                        text = headline,
                        color = c.primaryText,
                        fontSize = if (headline.length > 18) 13.sp else 18.sp,
                        fontWeight = FontWeight.Bold,
                        fontFamily = if (st.egress.ip.isNotBlank() && (state.vpnActive || canConnect)) FontFamily.Monospace else FontFamily.Default,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    val subtitle = if (!state.vpnActive && !canConnect) {
                        "请先前往「订阅」页导入配置后再连接"
                    } else {
                        buildString {
                            if (st.egress.country.isNotBlank()) append(st.egress.country)
                            if (st.egress.org.isNotBlank()) {
                                if (isNotEmpty()) append(" · ")
                                append(st.egress.org)
                            }
                            if (isEmpty()) {
                                when {
                                    activeList.size >= 2 -> append("混合池 · ${activeList.size} 个订阅 · ${activeList.sumOf { it.nodeCount }} 节点")
                                    activeList.size == 1 -> append(activeList[0].name)
                                    else -> append("尚未导入订阅")
                                }
                            }
                        }
                    }
                    Text(
                        text = subtitle,
                        color = c.secondaryText,
                        fontSize = 11.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }

                Spacer(Modifier.width(8.dp))

                BePrimaryButton(
                    text = when {
                        state.vpnActive -> "断开"
                        !canConnect -> "去导入"
                        else -> "连接"
                    },
                    onClick = if (!state.vpnActive && !canConnect) onOpenProfiles else onToggleVpn,
                    enabled = state.daemonReady && !state.vpnBusy,
                    tone = if (state.vpnActive) c.red else c.accent,
                )
            }

            if (!state.daemonError.isNullOrBlank()) {
                Spacer(Modifier.height(5.dp))
                Text(text = state.daemonError, color = c.red, fontSize = 11.sp)
            }
        }

        // Inline Outbound Mode Bar
        BeCard {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Text("出站模式", color = c.secondaryText, fontSize = 12.sp, fontWeight = FontWeight.Medium)
                BeSegmentedBar(
                    options = listOf("rule" to "规则", "global" to "全局", "direct" to "直连"),
                    selectedKey = st.settings.mode,
                    onSelect = onSelectMode,
                    modifier = Modifier.weight(1f),
                )
            }
            if (st.hasActiveProfile && st.tailscale.enabled) {
                Spacer(Modifier.height(8.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text("网络代理", color = c.primaryText, fontSize = 13.sp, fontWeight = FontWeight.Medium)
                        Text(
                            text = if (st.settings.proxyEnabled) "同时接管公网代理与 Tailscale 组网" else "仅保持 Tailscale 组网，不接管公网流量",
                            color = c.secondaryText,
                            fontSize = 11.sp,
                        )
                    }
                    Switch(
                        checked = st.settings.proxyEnabled,
                        onCheckedChange = onToggleProxyEnabled,
                    )
                }
            }
        }

        // Compact Real-time Speed + Sparkline
        BeCard {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                Column {
                    Row(verticalAlignment = Alignment.Bottom, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text("下载", color = c.secondaryText, fontSize = 10.5.sp)
                        Text("累计 ${formatBytes(st.downloadTotal)}", color = c.secondaryText, fontSize = 10.sp)
                    }
                    Text(
                        formatSpeed(st.traffic.down),
                        color = c.primaryText,
                        fontSize = 15.5.sp,
                        fontWeight = FontWeight.Bold,
                        fontFamily = FontFamily.Monospace,
                    )
                }
                Column(horizontalAlignment = Alignment.End) {
                    Row(verticalAlignment = Alignment.Bottom, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text("累计 ${formatBytes(st.uploadTotal)}", color = c.secondaryText, fontSize = 10.sp)
                        Text("上传", color = c.secondaryText, fontSize = 10.5.sp)
                    }
                    Text(
                        formatSpeed(st.traffic.up),
                        color = c.primaryText,
                        fontSize = 15.5.sp,
                        fontWeight = FontWeight.Bold,
                        fontFamily = FontFamily.Monospace,
                    )
                }
            }
            Spacer(Modifier.height(6.dp))
            TrafficSparkline(
                samples = state.trafficHistory,
                downColor = c.accent,
                upColor = c.green,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(36.dp),
            )
        }

        // Active Profile & Rules Summary
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            BeCard(modifier = Modifier.weight(1f)) {
                Text("当前订阅", color = c.secondaryText, fontSize = 10.5.sp)
                Spacer(Modifier.height(2.dp))
                Text(
                    text = st.activeProfile?.name ?: "未选择",
                    color = c.primaryText,
                    fontSize = 14.sp,
                    fontWeight = FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = "${st.activeProfile?.nodeCount ?: 0} 节点",
                    color = c.secondaryText,
                    fontSize = 11.sp,
                )
            }
            BeCard(modifier = Modifier.weight(1f)) {
                Text("规则配置", color = c.secondaryText, fontSize = 10.5.sp)
                Spacer(Modifier.height(2.dp))
                Text(
                    text = "${st.rulesSummary.enabledCustomCount} 自定义",
                    color = c.primaryText,
                    fontSize = 14.sp,
                    fontWeight = FontWeight.SemiBold,
                )
                Text(
                    text = "${st.rulesSummary.enabledRuleSetCount}/${st.rulesSummary.ruleSetCount} 规则集",
                    color = c.secondaryText,
                    fontSize = 11.sp,
                )
            }
        }

        // Service Connectivity Card
        BeCard {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("连通性检测", color = c.primaryText, fontSize = 13.sp, fontWeight = FontWeight.SemiBold)
                IconButton(onClick = onRefreshDiagnostics, modifier = Modifier.size(26.dp)) {
                    Icon(Icons.Rounded.Refresh, contentDescription = "检测", tint = c.secondaryText, modifier = Modifier.size(16.dp))
                }
            }
            if (st.services.services.isEmpty()) {
                Text("点击右上角刷新以检测出口 IP 与常用服务延迟", color = c.secondaryText, fontSize = 11.sp)
            } else {
                Spacer(Modifier.height(4.dp))
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    st.services.services.take(4).forEach { item ->
                        BeStatusPill(
                            label = if (item.ok) "${item.name} ${item.delayMs}ms" else "${item.name} 超时",
                            tone = if (item.ok) c.green else c.red,
                        )
                    }
                }
            }
        }

        // Quick Tools Bar (Connections / Logs / Settings)
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            BeSecondaryButton(
                text = "连接 (${st.activeConnections})",
                onClick = onOpenConnections,
                modifier = Modifier.weight(1f),
            )
            BeSecondaryButton(
                text = "日志",
                onClick = onOpenLogs,
                modifier = Modifier.weight(1f),
            )
            BeSecondaryButton(
                text = "设置",
                onClick = onOpenSettings,
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun TrafficSparkline(
    samples: List<TrafficSample>,
    downColor: Color,
    upColor: Color,
    modifier: Modifier = Modifier,
) {
    Canvas(modifier = modifier) {
        if (samples.size < 2) return@Canvas
        val maxVal = samples.maxOf { maxOf(it.down, it.up) }.coerceAtLeast(1024L).toFloat()
        val stepX = size.width / (samples.size - 1).coerceAtLeast(1)

        fun buildPath(selector: (TrafficSample) -> Long): Path {
            val p = Path()
            samples.forEachIndexed { idx, s ->
                val x = idx * stepX
                val y = size.height - (selector(s).toFloat() / maxVal) * (size.height - 4f) - 2f
                if (idx == 0) p.moveTo(x, y) else p.lineTo(x, y)
            }
            return p
        }

        drawPath(buildPath { it.down }, color = downColor, style = Stroke(width = 2.5f, cap = StrokeCap.Round))
        drawPath(buildPath { it.up }, color = upColor, style = Stroke(width = 2f, cap = StrokeCap.Round))
    }
}
