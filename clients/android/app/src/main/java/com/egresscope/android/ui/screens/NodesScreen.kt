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
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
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
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.theme.LocalBeColors

@Composable
fun NodesScreen(
    state: EgresscopeUiState,
    onSelectProxy: (group: String, target: String) -> Unit,
    onTestGroupDelay: (group: String) -> Unit,
) {
    val c = LocalBeColors.current
    val groups = remember(state.proxies) {
        val preferred = listOf(
            "🚀 节点选择", "🔧 手动切换", "🌐 Tailscale",
            "🇺🇸 美国", "🇯🇵 日本", "🇭🇰 香港", "🇸🇬 新加坡",
            "💬 Ai平台", "🐙 GitHub", "🔍 谷歌服务", "🎵 TikTok",
            "📹 油管视频", "🎥 奈飞视频", "🎬 Disney+", "🎞️ HBO",
            "🎓 学术资源", "🪙 加密货币", "📲 电报信息"
        )
        state.proxies.values
            .filter { it.all.isNotEmpty() && it.name != "GLOBAL" }
            .sortedWith(
                compareBy<com.egresscope.android.data.ProxyNode> {
                    val idx = preferred.indexOf(it.name)
                    if (idx >= 0) idx else 100
                }.thenBy { it.name }
            )
    }

    var selectedGroupName by remember(groups) {
        mutableStateOf(groups.firstOrNull()?.name ?: "")
    }
    val activeGroup = groups.firstOrNull { it.name == selectedGroupName } ?: groups.firstOrNull()

    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 12.dp, vertical = 6.dp),
    ) {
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
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(activeGroup.name, color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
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
                                    text = node?.type ?: "",
                                    color = c.secondaryText,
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
