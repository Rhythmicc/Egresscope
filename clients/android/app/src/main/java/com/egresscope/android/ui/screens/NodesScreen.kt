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
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.FilterChip
import androidx.compose.material3.FilterChipDefaults
import androidx.compose.material3.Surface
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
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.theme.LocalBeColors

@Composable
fun NodesScreen(
    state: EgresscopeUiState,
    onSelectProxy: (group: String, target: String) -> Unit,
    onTestGroupDelay: (group: String) -> Unit,
) {
    val c = LocalBeColors.current
    val groups = remember(state.proxies) {
        val preferred = listOf("🚀 节点选择", "🔧 手动切换", "🇺🇸 美国", "🇯🇵 日本", "🇭🇰 香港", "🇸🇬 新加坡", "💬 Ai平台", "🌐 Tailscale")
        val allGroups = state.proxies.values
            .filter { it.all.isNotEmpty() && it.name != "GLOBAL" }
            .sortedWith(
                compareBy<com.egresscope.android.data.ProxyNode> {
                    val idx = preferred.indexOf(it.name)
                    if (idx >= 0) idx else 100
                }.thenBy { it.name }
            )
        allGroups
    }

    var selectedGroupName by remember(groups) {
        mutableStateOf(groups.firstOrNull()?.name ?: "")
    }
    val activeGroup = groups.firstOrNull { it.name == selectedGroupName } ?: groups.firstOrNull()

    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 16.dp, vertical = 10.dp),
    ) {
        if (groups.isEmpty()) {
            BeCard {
                Text("暂无策略组", color = c.primaryText, fontWeight = FontWeight.SemiBold)
                Spacer(Modifier.height(4.dp))
                Text("请先在「订阅」页导入订阅链接或本地 YAML 配置。", color = c.secondaryText, fontSize = 13.sp)
            }
            return
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            groups.forEach { g ->
                FilterChip(
                    selected = g.name == activeGroup?.name,
                    onClick = { selectedGroupName = g.name },
                    label = { Text(g.name, fontSize = 12.sp, maxLines = 1) },
                    colors = FilterChipDefaults.filterChipColors(
                        selectedContainerColor = c.accent,
                        selectedLabelColor = androidx.compose.ui.graphics.Color.White,
                    ),
                )
            }
        }

        Spacer(Modifier.height(8.dp))

        if (activeGroup != null) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(activeGroup.name, color = c.primaryText, fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
                    Text(
                        "当前：${activeGroup.now.ifBlank { "-" }} · 共 ${activeGroup.all.size} 项",
                        color = c.secondaryText,
                        fontSize = 12.sp,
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

            Spacer(Modifier.height(10.dp))

            LazyColumn(
                verticalArrangement = Arrangement.spacedBy(8.dp),
                contentPadding = PaddingValues(bottom = 16.dp),
            ) {
                items(activeGroup.all, key = { "${activeGroup.name}:$it" }) { nodeName ->
                    val node = state.proxies[nodeName]
                    val isSelected = activeGroup.now == nodeName
                    val delay = node?.latestDelay ?: 0
                    Surface(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable { onSelectProxy(activeGroup.name, nodeName) },
                        shape = RoundedCornerShape(12.dp),
                        color = if (isSelected) c.accent.copy(alpha = 0.12f) else c.surface,
                        border = BorderStroke(1.dp, if (isSelected) c.accent else c.border),
                    ) {
                        Row(
                            modifier = Modifier.padding(horizontal = 14.dp, vertical = 12.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = nodeName,
                                    color = c.primaryText,
                                    fontSize = 14.sp,
                                    fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Medium,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                if (!node?.type.isNullOrBlank()) {
                                    Text(
                                        text = node?.type ?: "",
                                        color = c.secondaryText,
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                    )
                                }
                            }
                            if (delay > 0) {
                                val tone = when {
                                    delay < 180 -> c.green
                                    delay < 450 -> c.orange
                                    else -> c.red
                                }
                                BeStatusPill(label = "${delay}ms", tone = tone)
                            }
                        }
                    }
                }
            }
        }
    }
}
