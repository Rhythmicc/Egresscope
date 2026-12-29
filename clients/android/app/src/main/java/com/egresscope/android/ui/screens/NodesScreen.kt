package com.egresscope.android.ui.screens

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.data.SmartGroupSnapshot
import com.egresscope.android.data.SmartNodeSnapshot
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.theme.LocalBeColors
import java.util.Locale

private enum class NodesSubMode(val label: String) {
    Groups("策略组"),
    Smart("智能选路"),
}

@Composable
fun NodesScreen(
    state: EgresscopeUiState,
    onSelectProxy: (group: String, target: String) -> Unit,
    onTestGroupDelay: (group: String) -> Unit,
    onRefreshSmart: () -> Unit = {},
    onResetSmart: (group: String?) -> Unit = {},
) {
    val c = LocalBeColors.current
    var subMode by remember { mutableStateOf(NodesSubMode.Groups) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 12.dp, vertical = 6.dp),
    ) {
        // Compact mode switcher: 策略组 | 智能选路
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            NodesSubMode.entries.forEach { mode ->
                val selected = mode == subMode
                Surface(
                    modifier = Modifier
                        .weight(1f)
                        .clickable {
                            subMode = mode
                            if (mode == NodesSubMode.Smart) onRefreshSmart()
                        },
                    shape = RoundedCornerShape(8.dp),
                    color = if (selected) c.accent else c.surface,
                    border = BorderStroke(1.dp, if (selected) c.accent else c.border),
                ) {
                    Text(
                        text = mode.label,
                        color = if (selected) Color.White else c.primaryText,
                        fontSize = 12.sp,
                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        modifier = Modifier.padding(vertical = 6.dp, horizontal = 10.dp),
                    )
                }
            }
        }

        Spacer(Modifier.height(7.dp))

        if (subMode == NodesSubMode.Smart) {
            SmartRoutingPanel(
                state = state,
                onRefresh = onRefreshSmart,
                onReset = onResetSmart,
            )
            return
        }

        val groups = remember(state.proxies) {
            val hiddenInternal = setOf("GLOBAL", "🌐 Tailscale", "Tailscale", "🛑 全球拦截", "🍃 应用净化")
            val preferred = listOf(
                "🚀 节点选择", "🔧 手动切换",
                "🇺🇸 美国", "🇯🇵 日本", "🇭🇰 香港", "🇸🇬 新加坡",
                "💬 Ai平台", "🐙 GitHub", "🔍 谷歌服务", "🎵 TikTok",
                "📹 油管视频", "🎥 奈飞视频", "🎬 Disney+", "🎞️ HBO",
                "🎓 学术资源", "🪙 加密货币", "📲 电报信息"
            )
            state.proxies.values
                .filter { it.all.isNotEmpty() && it.name !in hiddenInternal }
                .sortedWith(
                    compareBy<com.egresscope.android.data.ProxyNode> {
                        val idx = preferred.indexOf(it.name)
                        if (idx >= 0) idx else 100
                    }.thenBy {
                        when {
                            it.name.endsWith("智能") || it.type == "Smart" -> 0
                            it.name.endsWith("最佳") || it.type == "URLTest" -> 1
                            it.name.endsWith("均衡") || it.type == "LoadBalance" -> 2
                            else -> 3
                        }
                    }.thenBy { it.name }
                )
        }

        var selectedGroupName by remember(groups) {
            mutableStateOf(groups.firstOrNull()?.name ?: "")
        }
        val activeGroup = groups.firstOrNull { it.name == selectedGroupName } ?: groups.firstOrNull()

        if (groups.isEmpty()) {
            BeCard {
                Text("暂无策略组", color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
                Spacer(Modifier.height(3.dp))
                Text("请先在「订阅」页导入订阅链接或本地 YAML 配置。", color = c.secondaryText, fontSize = 12.sp)
            }
            return
        }

        // Compact group selector chips
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            groups.forEach { g ->
                val selected = g.name == activeGroup?.name
                Surface(
                    modifier = Modifier.clickable { selectedGroupName = g.name },
                    shape = RoundedCornerShape(8.dp),
                    color = if (selected) c.accent else c.surface,
                    border = BorderStroke(1.dp, if (selected) c.accent else c.border),
                ) {
                    Text(
                        text = g.name,
                        color = if (selected) Color.White else c.primaryText,
                        fontSize = 11.5.sp,
                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        maxLines = 1,
                        modifier = Modifier.padding(horizontal = 10.dp, vertical = 5.dp),
                    )
                }
            }
        }

        Spacer(Modifier.height(6.dp))

        if (activeGroup != null) {
            val typeBadge = when (activeGroup.type) {
                "Selector" -> "手动"
                "Smart" -> "智能"
                "URLTest" -> "最佳"
                "LoadBalance" -> "均衡"
                "Fallback" -> "故障转移"
                else -> activeGroup.type
            }
            val smartGroupSnap = state.smartStatus.groups.firstOrNull { it.name == activeGroup.name }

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
                        Text(activeGroup.name, color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
                        BeStatusPill(
                            label = typeBadge,
                            tone = if (activeGroup.type == "Smart") c.accent else c.secondaryText,
                        )
                    }
                    Text(
                        "当前：${activeGroup.now.ifBlank { "-" }} · 共 ${activeGroup.all.size} 项",
                        color = c.secondaryText,
                        fontSize = 11.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                BeSecondaryButton(
                    text = if (state.testingGroup == activeGroup.name) "测速中…" else "一键测速",
                    enabled = state.testingGroup == null,
                    onClick = { onTestGroupDelay(activeGroup.name) },
                )
            }

            Spacer(Modifier.height(7.dp))

            // High-density 2-column node grid
            LazyVerticalGrid(
                columns = GridCells.Fixed(2),
                horizontalArrangement = Arrangement.spacedBy(7.dp),
                verticalArrangement = Arrangement.spacedBy(7.dp),
                contentPadding = PaddingValues(bottom = 12.dp),
                modifier = Modifier.fillMaxSize(),
            ) {
                items(activeGroup.all, key = { "${activeGroup.name}:$it" }) { nodeName ->
                    val node = state.proxies[nodeName]
                    val smartNode = smartGroupSnap?.nodes?.firstOrNull { it.name == nodeName }
                    val isSelected = activeGroup.now == nodeName
                    val delay = node?.latestDelay ?: 0
                    Surface(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable { onSelectProxy(activeGroup.name, nodeName) },
                        shape = RoundedCornerShape(10.dp),
                        color = if (isSelected) c.accent.copy(alpha = 0.14f) else c.surface,
                        border = BorderStroke(1.dp, if (isSelected) c.accent else c.border),
                    ) {
                        Column(
                            modifier = Modifier.padding(horizontal = 10.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            Text(
                                text = nodeName,
                                color = c.primaryText,
                                fontSize = 12.5.sp,
                                fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Medium,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = smartNode?.let {
                                        String.format(Locale.US, "%.0f分", it.score)
                                    } ?: (node?.type ?: ""),
                                    color = if (smartNode != null) c.accent else c.secondaryText,
                                    fontSize = 10.sp,
                                    fontFamily = FontFamily.Monospace,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f),
                                )
                                if (delay > 0) {
                                    val tone = when {
                                        delay < 180 -> c.green
                                        delay < 450 -> c.orange
                                        else -> c.red
                                    }
                                    Text(
                                        text = "${delay}ms",
                                        color = tone,
                                        fontSize = 10.5.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        fontFamily = FontFamily.Monospace,
                                    )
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
private fun SmartRoutingPanel(
    state: EgresscopeUiState,
    onRefresh: () -> Unit,
    onReset: (String?) -> Unit,
) {
    val c = LocalBeColors.current
    val smart = state.smartStatus
    var selectedGroup by remember(smart.groups) {
        mutableStateOf(smart.groups.firstOrNull()?.name ?: "")
    }
    val activeGroup: SmartGroupSnapshot? =
        smart.groups.firstOrNull { it.name == selectedGroup } ?: smart.groups.firstOrNull()

    LaunchedEffect(Unit) {
        onRefresh()
    }

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
        contentPadding = PaddingValues(bottom = 14.dp),
    ) {
        item {
            BeCard {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text("在线智能选路引擎", color = c.primaryText, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold)
                        Text(
                            smart.algorithm,
                            color = c.accent,
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                        )
                    }
                    BeSecondaryButton(
                        text = "重置全部",
                        enabled = !state.busyAction,
                        onClick = { onReset(null) },
                    )
                }
                Spacer(Modifier.height(6.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    SmartMetricBox("决策", "${smart.totalDecisions}", c.accent, Modifier.weight(1f))
                    SmartMetricBox("故障救回", "${smart.totalFailovers}", c.green, Modifier.weight(1f))
                    SmartMetricBox("记忆站点", "${smart.trackedSites}", c.orange, Modifier.weight(1f))
                }
            }
        }

        if (smart.groups.isEmpty()) {
            item {
                BeCard {
                    Text("暂无智能组数据", color = c.primaryText, fontSize = 13.sp, fontWeight = FontWeight.SemiBold)
                    Spacer(Modifier.height(2.dp))
                    Text("导入订阅并连接后，各地区的「智能」组将自动采集 TTFB、成功率与站点偏好。", color = c.secondaryText, fontSize = 11.5.sp)
                }
            }
            return@LazyColumn
        }

        item {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                smart.groups.forEach { g ->
                    val selected = g.name == activeGroup?.name
                    Surface(
                        modifier = Modifier.clickable { selectedGroup = g.name },
                        shape = RoundedCornerShape(8.dp),
                        color = if (selected) c.accent else c.surface,
                        border = BorderStroke(1.dp, if (selected) c.accent else c.border),
                    ) {
                        Text(
                            text = "${g.name} (${g.memberCount})",
                            color = if (selected) Color.White else c.primaryText,
                            fontSize = 11.5.sp,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                            modifier = Modifier.padding(horizontal = 10.dp, vertical = 5.dp),
                        )
                    }
                }
            }
        }

        if (activeGroup != null) {
            item {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        "节点实时评分 · 决策 ${activeGroup.decisions} / 切回 ${activeGroup.failovers}",
                        color = c.secondaryText,
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                    )
                    BeSecondaryButton(
                        text = "重置本组",
                        enabled = !state.busyAction,
                        onClick = { onReset(activeGroup.name) },
                    )
                }
            }

            itemsIndexed(activeGroup.nodes, key = { _, n -> "${activeGroup.name}:${n.name}" }) { idx, node ->
                SmartNodeRow(rank = idx + 1, node = node)
            }

            item {
                BeCard {
                    Text(
                        "站点偏好记忆（${activeGroup.siteCount} 个站点）",
                        color = c.primaryText,
                        fontSize = 13.sp,
                        fontWeight = FontWeight.SemiBold,
                    )
                    Spacer(Modifier.height(5.dp))
                    if (activeGroup.sites.isEmpty()) {
                        Text("暂无站点记忆，正常上网后会自动按域名记住最稳出口。", color = c.secondaryText, fontSize = 11.5.sp)
                    } else {
                        Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                            activeGroup.sites.forEach { site ->
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Column(modifier = Modifier.weight(1f)) {
                                        Text(
                                            text = site.site,
                                            color = c.primaryText,
                                            fontSize = 12.sp,
                                            fontFamily = FontFamily.Monospace,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                        Text(
                                            text = "→ ${site.preferredNode}",
                                            color = c.accent,
                                            fontSize = 11.sp,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                    }
                                    Text(
                                        text = if (site.ttfbMs > 0) {
                                            String.format(Locale.US, "%.0fms · %.0f%%", site.ttfbMs, site.successRate)
                                        } else {
                                            String.format(Locale.US, "%.0f%% · %d次", site.successRate, site.samples)
                                        },
                                        color = c.secondaryText,
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                    )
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
private fun SmartMetricBox(label: String, value: String, tone: Color, modifier: Modifier = Modifier) {
    val c = LocalBeColors.current
    Surface(
        modifier = modifier,
        shape = RoundedCornerShape(8.dp),
        color = c.background,
        border = BorderStroke(1.dp, c.border),
    ) {
        Column(modifier = Modifier.padding(horizontal = 8.dp, vertical = 6.dp)) {
            Text(label, color = c.secondaryText, fontSize = 10.sp)
            Text(value, color = tone, fontSize = 14.sp, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace)
        }
    }
}

@Composable
private fun SmartNodeRow(rank: Int, node: SmartNodeSnapshot) {
    val c = LocalBeColors.current
    val scoreColor = when {
        node.circuitOpen -> c.red
        node.score >= 75.0 -> c.green
        node.score >= 45.0 -> c.orange
        else -> c.red
    }
    Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(10.dp),
        color = c.surface,
        border = BorderStroke(1.dp, c.border),
    ) {
        Row(
            modifier = Modifier.padding(horizontal = 10.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = "#$rank",
                        color = c.secondaryText,
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                    )
                    Text(
                        text = node.name,
                        color = c.primaryText,
                        fontSize = 12.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (node.circuitOpen) {
                        BeStatusPill("熔断 ${node.cooldownSec}s", c.red)
                    } else if (node.reason.isNotBlank()) {
                        BeStatusPill(node.reason, c.secondaryText)
                    }
                }
                val ttfbText = if (node.ttfbMs > 0) String.format(Locale.US, "TTFB %.0fms", node.ttfbMs) else "TTFB -"
                val pingText = if (node.urlTestMs in 1..65534) "Ping ${node.urlTestMs}ms" else "Ping -"
                Text(
                    text = String.format(Locale.US, "%s · %s · %.0f%% · %d样本", ttfbText, pingText, node.successRate, node.samples),
                    color = c.secondaryText,
                    fontSize = 10.5.sp,
                    fontFamily = FontFamily.Monospace,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Text(
                text = String.format(Locale.US, "%.1f", node.score),
                color = scoreColor,
                fontSize = 14.sp,
                fontWeight = FontWeight.Bold,
                fontFamily = FontFamily.Monospace,
                modifier = Modifier.padding(start = 8.dp),
            )
        }
    }
}
