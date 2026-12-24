package com.egresscope.android.ui.screens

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
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.data.ProfileItem
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BePrimaryButton
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.components.formatBytes
import com.egresscope.android.ui.theme.LocalBeColors

@Composable
fun ProfilesScreen(
    state: EgresscopeUiState,
    onAddSubscription: (name: String, url: String) -> Unit,
    onImportLocalYaml: () -> Unit,
    onEditProfile: (id: String, name: String, url: String?) -> Unit,
    onRefreshProfile: (id: String) -> Unit,
    onActivateProfile: (id: String) -> Unit,
    onToggleProfile: (id: String, enabled: Boolean) -> Unit,
    onDeleteProfile: (id: String) -> Unit,
) {
    val c = LocalBeColors.current
    var showAddDialog by remember { mutableStateOf(false) }
    var editingProfile by remember { mutableStateOf<ProfileItem?>(null) }
    val activeIds = state.activeProfileIds.ifEmpty {
        if (state.activeProfileId.isNotBlank()) listOf(state.activeProfileId) else emptyList()
    }
    val activeProfiles = state.profiles.filter { it.id in activeIds }
    val isHybridPool = activeProfiles.size >= 2

    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 12.dp, vertical = 8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            BePrimaryButton(
                text = "+ 添加订阅链接",
                onClick = { showAddDialog = true },
                modifier = Modifier.weight(1f),
            )
            BeSecondaryButton(
                text = "导入 YAML",
                onClick = onImportLocalYaml,
            )
        }

        Spacer(Modifier.height(8.dp))

        if (state.profiles.isEmpty()) {
            BeCard {
                Text("尚未添加任何订阅", color = c.primaryText, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
                Spacer(Modifier.height(3.dp))
                Text(
                    "导入 Clash/Mihomo 订阅链接或本地 YAML 后，Egresscope 会自动提取节点并套用统一分流模板与规则集。",
                    color = c.secondaryText,
                    fontSize = 12.sp,
                )
            }
        } else {
            LazyColumn(
                verticalArrangement = Arrangement.spacedBy(7.dp),
                contentPadding = PaddingValues(bottom = 12.dp),
            ) {
                if (isHybridPool) {
                    item(key = "hybrid-pool-banner") {
                        val totalNodes = activeProfiles.sumOf { it.nodeCount }
                        BeCard {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = "混合节点池",
                                    color = c.primaryText,
                                    fontSize = 14.sp,
                                    fontWeight = FontWeight.SemiBold,
                                )
                                BeStatusPill(
                                    label = "${activeProfiles.size} 个订阅 · $totalNodes 节点",
                                    tone = c.green,
                                )
                            }
                            Spacer(Modifier.height(3.dp))
                            Text(
                                text = "已开启多订阅混用：${activeProfiles.joinToString(" + ") { it.name }}",
                                color = c.secondaryText,
                                fontSize = 11.sp,
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
                items(state.profiles, key = { it.id }) { prof ->
                    val active = prof.id in activeIds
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
                                    Text(
                                        text = prof.name,
                                        color = c.primaryText,
                                        fontSize = 15.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    if (active) {
                                        BeStatusPill(label = if (isHybridPool) "节点池中" else "使用中", tone = c.green)
                                    }
                                }
                                Text(
                                    text = "${if (prof.sourceType == "local_yaml") "本地 YAML" else "订阅"} · ${prof.nodeCount} 节点",
                                    color = c.secondaryText,
                                    fontSize = 12.sp,
                                )
                            }
                            Switch(
                                checked = active,
                                onCheckedChange = { checked -> onToggleProfile(prof.id, checked) },
                            )
                        }

                        if (prof.totalBytes > 0) {
                            val used = prof.uploadBytes + prof.downloadBytes
                            val ratio = (used.toFloat() / prof.totalBytes.toFloat()).coerceIn(0f, 1f)
                            Spacer(Modifier.height(8.dp))
                            LinearProgressIndicator(
                                progress = { ratio },
                                modifier = Modifier.fillMaxWidth(),
                                color = c.accent,
                                trackColor = c.surfaceInset,
                            )
                            Spacer(Modifier.height(4.dp))
                            Text(
                                text = "已用 ${formatBytes(used)} / ${formatBytes(prof.totalBytes)}",
                                color = c.secondaryText,
                                fontSize = 11.sp,
                            )
                        }

                        Spacer(Modifier.height(10.dp))
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (prof.sourceType == "subscription") {
                                BeSecondaryButton(
                                    text = "刷新",
                                    onClick = { onRefreshProfile(prof.id) },
                                )
                            }
                            BeSecondaryButton(
                                text = "编辑",
                                onClick = { editingProfile = prof },
                            )
                            BeSecondaryButton(
                                text = "删除",
                                destructive = true,
                                onClick = { onDeleteProfile(prof.id) },
                            )
                        }
                    }
                }
            }
        }
    }

    if (showAddDialog) {
        var name by remember { mutableStateOf("") }
        var url by remember { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = { showAddDialog = false },
            title = { Text("添加订阅链接") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    OutlinedTextField(
                        value = name,
                        onValueChange = { name = it },
                        label = { Text("订阅名称") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    OutlinedTextField(
                        value = url,
                        onValueChange = { url = it },
                        label = { Text("订阅 URL (http/https)") },
                        maxLines = 3,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            },
            confirmButton = {
                TextButton(
                    enabled = url.isNotBlank(),
                    onClick = {
                        onAddSubscription(name.ifBlank { "我的订阅" }, url.trim())
                        showAddDialog = false
                    },
                ) { Text("导入") }
            },
            dismissButton = {
                TextButton(onClick = { showAddDialog = false }) { Text("取消") }
            },
        )
    }

    editingProfile?.let { prof ->
        var name by remember(prof.id) { mutableStateOf(prof.name) }
        var newUrl by remember(prof.id) { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = { editingProfile = null },
            title = { Text("编辑订阅") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    OutlinedTextField(
                        value = name,
                        onValueChange = { name = it },
                        label = { Text("名称") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    if (prof.sourceType == "subscription") {
                        OutlinedTextField(
                            value = newUrl,
                            onValueChange = { newUrl = it },
                            label = { Text("新订阅链接（留空则保持不变）") },
                            maxLines = 3,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = name.isNotBlank(),
                    onClick = {
                        onEditProfile(prof.id, name.trim(), newUrl.trim().ifBlank { null })
                        editingProfile = null
                    },
                ) { Text("保存") }
            },
            dismissButton = {
                TextButton(onClick = { editingProfile = null }) { Text("取消") }
            },
        )
    }
}
