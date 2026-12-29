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
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.ArrowDownward
import androidx.compose.material.icons.rounded.ArrowUpward
import androidx.compose.material.icons.rounded.Delete
import androidx.compose.material.icons.rounded.Edit
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExposedDropdownMenuBox
import androidx.compose.material3.ExposedDropdownMenuDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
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
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.data.CustomRuleItem
import com.egresscope.android.data.RuleSetItem
import com.egresscope.android.ui.EgresscopeUiState
import com.egresscope.android.ui.components.BeCard
import com.egresscope.android.ui.components.BePrimaryButton
import com.egresscope.android.ui.components.BeSecondaryButton
import com.egresscope.android.ui.components.BeSegmentedBar
import com.egresscope.android.ui.components.BeStatusPill
import com.egresscope.android.ui.theme.LocalBeColors

@Composable
fun RulesScreen(
    state: EgresscopeUiState,
    onAddCustomRule: (content: String, placement: String, note: String) -> Unit,
    onUpdateCustomRule: (id: String, content: String, placement: String, note: String, enabled: Boolean) -> Unit,
    onDeleteCustomRule: (id: String) -> Unit,
    onMoveCustomRule: (id: String, direction: String) -> Unit,
    onSaveRuleSet: (item: RuleSetItem, isNew: Boolean) -> Unit,
    onDeleteRuleSet: (id: String) -> Unit,
    onMoveRuleSet: (id: String, direction: String) -> Unit,
    onRefreshRuleSets: () -> Unit,
    onResetRuleSets: () -> Unit,
    onTraceRoute: (target: String) -> Unit = {},
    onClearTrace: () -> Unit = {},
) {
    val c = LocalBeColors.current
    val ws = state.rules
    var subTab by remember { mutableStateOf("custom") }
    var query by remember { mutableStateOf("") }
    var traceInput by remember { mutableStateOf(state.routeTrace?.target.orEmpty()) }
    LaunchedEffect(state.routeTrace?.target) {
        val t = state.routeTrace?.target.orEmpty()
        if (traceInput.isBlank() && t.isNotBlank()) traceInput = t
    }
    var editingRule by remember { mutableStateOf<CustomRuleItem?>(null) }
    var showNewRule by remember { mutableStateOf(false) }
    var editingRuleSet by remember { mutableStateOf<RuleSetItem?>(null) }
    var showNewRuleSet by remember { mutableStateOf(false) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 12.dp, vertical = 8.dp),
    ) {
        BeSegmentedBar(
            options = listOf(
                "custom" to "自定义规则 (${ws.customRules.size})",
                "sets" to "规则集 (${ws.summary.enabledRuleSetCount}/${ws.ruleSets.size})",
            ),
            selectedKey = subTab,
            onSelect = { subTab = it },
        )

        Spacer(Modifier.height(7.dp))

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            OutlinedTextField(
                value = traceInput,
                onValueChange = { traceInput = it },
                placeholder = { Text("输入域名/IP 测试分流走向", fontSize = 11.5.sp) },
                singleLine = true,
                modifier = Modifier.weight(1f),
            )
            BeSecondaryButton(
                text = if (state.tracingRoute) "…" else "诊断",
                enabled = traceInput.isNotBlank() && !state.tracingRoute,
                onClick = { onTraceRoute(traceInput.trim()) },
            )
        }
        state.routeTrace?.let { trace ->
            Spacer(Modifier.height(4.dp))
            BeCard(padding = PaddingValues(horizontal = 10.dp, vertical = 6.dp)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(
                        text = "${trace.matchedRule}  ·  ${trace.chains.joinToString(" › ")}",
                        color = c.accent,
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                    TextButton(onClick = onClearTrace) { Text("清除", fontSize = 11.sp) }
                }
            }
        }

        Spacer(Modifier.height(6.dp))

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            OutlinedTextField(
                value = query,
                onValueChange = { query = it },
                placeholder = { Text("搜索域名 / 规则 / 策略", fontSize = 12.sp) },
                singleLine = true,
                modifier = Modifier.weight(1f),
            )
            if (subTab == "custom") {
                BePrimaryButton(text = "+ 规则", onClick = { showNewRule = true })
            } else {
                BePrimaryButton(text = "+ 规则集", onClick = { showNewRuleSet = true })
            }
        }

        if (subTab == "sets") {
            Spacer(Modifier.height(6.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                BeSecondaryButton(
                    text = "刷新远端规则",
                    onClick = onRefreshRuleSets,
                    modifier = Modifier.weight(1f),
                )
                BeSecondaryButton(
                    text = "恢复默认",
                    destructive = true,
                    onClick = onResetRuleSets,
                )
            }
        }

        Spacer(Modifier.height(7.dp))

        if (subTab == "custom") {
            val filtered = remember(ws.customRules, query) {
                val q = query.trim().lowercase()
                if (q.isEmpty()) ws.customRules
                else ws.customRules.filter {
                    it.content.lowercase().contains(q) || it.note.lowercase().contains(q)
                }
            }
            if (filtered.isEmpty()) {
                BeCard {
                    Text("暂无自定义规则", color = c.primaryText, fontWeight = FontWeight.SemiBold)
                    Spacer(Modifier.height(4.dp))
                    Text(
                        "支持 DOMAIN-SUFFIX、DOMAIN、IP-CIDR、DOMAIN-KEYWORD 等 Mihomo 原生规则；保存即自动热重载，错误时自动回滚。",
                        color = c.secondaryText,
                        fontSize = 12.sp,
                    )
                }
            } else {
                LazyColumn(
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                    contentPadding = PaddingValues(bottom = 16.dp),
                ) {
                    itemsIndexed(filtered, key = { _, item -> item.id }) { idx, rule ->
                        BeCard(padding = PaddingValues(12.dp)) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    Switch(
                                        checked = rule.enabled,
                                        onCheckedChange = { checked ->
                                            onUpdateCustomRule(rule.id, rule.content, rule.placement, rule.note, checked)
                                        },
                                    )
                                    BeStatusPill(
                                        label = if (rule.placement == "after") "后置" else "前置",
                                        tone = if (rule.placement == "after") c.secondaryText else c.accent,
                                    )
                                }
                                Row {
                                    IconButton(
                                        onClick = { onMoveCustomRule(rule.id, "up") },
                                        enabled = idx > 0,
                                        modifier = Modifier.size(32.dp),
                                    ) {
                                        Icon(Icons.Rounded.ArrowUpward, contentDescription = "上移", modifier = Modifier.size(16.dp))
                                    }
                                    IconButton(
                                        onClick = { onMoveCustomRule(rule.id, "down") },
                                        enabled = idx < filtered.lastIndex,
                                        modifier = Modifier.size(32.dp),
                                    ) {
                                        Icon(Icons.Rounded.ArrowDownward, contentDescription = "下移", modifier = Modifier.size(16.dp))
                                    }
                                    IconButton(
                                        onClick = { editingRule = rule },
                                        modifier = Modifier.size(32.dp),
                                    ) {
                                        Icon(Icons.Rounded.Edit, contentDescription = "编辑", modifier = Modifier.size(16.dp))
                                    }
                                    IconButton(
                                        onClick = { onDeleteCustomRule(rule.id) },
                                        modifier = Modifier.size(32.dp),
                                    ) {
                                        Icon(Icons.Rounded.Delete, contentDescription = "删除", tint = c.red, modifier = Modifier.size(16.dp))
                                    }
                                }
                            }
                            Spacer(Modifier.height(4.dp))
                            Text(
                                text = rule.content,
                                color = if (rule.enabled) c.primaryText else c.secondaryText,
                                fontSize = 13.sp,
                                fontFamily = FontFamily.Monospace,
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                            )
                            if (rule.note.isNotBlank()) {
                                Text(text = rule.note, color = c.secondaryText, fontSize = 11.sp)
                            }
                        }
                    }
                }
            }
        } else {
            val filtered = remember(ws.ruleSets, query) {
                val q = query.trim().lowercase()
                if (q.isEmpty()) ws.ruleSets
                else ws.ruleSets.filter {
                    it.name.lowercase().contains(q) || it.policy.lowercase().contains(q) || it.url.lowercase().contains(q)
                }
            }
            LazyColumn(
                verticalArrangement = Arrangement.spacedBy(8.dp),
                contentPadding = PaddingValues(bottom = 16.dp),
            ) {
                itemsIndexed(filtered, key = { _, item -> item.id }) { idx, rs ->
                    BeCard(padding = PaddingValues(12.dp)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Row(
                                modifier = Modifier.weight(1f),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Switch(
                                    checked = rs.enabled,
                                    onCheckedChange = { checked ->
                                        onSaveRuleSet(rs.copy(enabled = checked), false)
                                    },
                                )
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = rs.name,
                                        color = if (rs.enabled) c.primaryText else c.secondaryText,
                                        fontSize = 14.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    Text(
                                        text = "${rs.policy} · ${rs.behavior}/${rs.format}",
                                        color = c.secondaryText,
                                        fontSize = 11.sp,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                            }
                            Row {
                                IconButton(
                                    onClick = { onMoveRuleSet(rs.id, "up") },
                                    enabled = idx > 0,
                                    modifier = Modifier.size(30.dp),
                                ) {
                                    Icon(Icons.Rounded.ArrowUpward, contentDescription = "上移", modifier = Modifier.size(16.dp))
                                }
                                IconButton(
                                    onClick = { onMoveRuleSet(rs.id, "down") },
                                    enabled = idx < filtered.lastIndex,
                                    modifier = Modifier.size(30.dp),
                                ) {
                                    Icon(Icons.Rounded.ArrowDownward, contentDescription = "下移", modifier = Modifier.size(16.dp))
                                }
                                IconButton(
                                    onClick = { editingRuleSet = rs },
                                    modifier = Modifier.size(30.dp),
                                ) {
                                    Icon(Icons.Rounded.Edit, contentDescription = "编辑", modifier = Modifier.size(16.dp))
                                }
                                IconButton(
                                    onClick = { onDeleteRuleSet(rs.id) },
                                    modifier = Modifier.size(30.dp),
                                ) {
                                    Icon(Icons.Rounded.Delete, contentDescription = "删除", tint = c.red, modifier = Modifier.size(16.dp))
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    if (showNewRule || editingRule != null) {
        val target = editingRule
        CustomRuleEditorDialog(
            initial = target,
            policies = ws.availablePolicies,
            onDismiss = {
                showNewRule = false
                editingRule = null
            },
            onSave = { content, placement, note ->
                if (target == null) {
                    onAddCustomRule(content, placement, note)
                } else {
                    onUpdateCustomRule(target.id, content, placement, note, target.enabled)
                }
                showNewRule = false
                editingRule = null
            },
        )
    }

    if (showNewRuleSet || editingRuleSet != null) {
        val target = editingRuleSet
        RuleSetEditorDialog(
            initial = target,
            policies = ws.availablePolicies,
            onDismiss = {
                showNewRuleSet = false
                editingRuleSet = null
            },
            onSave = { item ->
                onSaveRuleSet(item, target == null)
                showNewRuleSet = false
                editingRuleSet = null
            },
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun CustomRuleEditorDialog(
    initial: CustomRuleItem?,
    policies: List<String>,
    onDismiss: () -> Unit,
    onSave: (content: String, placement: String, note: String) -> Unit,
) {
    val defaultPolicy = policies.firstOrNull() ?: "🚀 节点选择"
    var mode by remember { mutableStateOf(if (initial == null) "visual" else "raw") }
    var ruleType by remember { mutableStateOf("DOMAIN-SUFFIX") }
    var payload by remember { mutableStateOf("") }
    var policy by remember { mutableStateOf(defaultPolicy) }
    var rawContent by remember { mutableStateOf(initial?.content ?: "") }
    var placement by remember { mutableStateOf(initial?.placement ?: "before") }
    var note by remember { mutableStateOf(initial?.note ?: "") }
    var typeExpanded by remember { mutableStateOf(false) }
    var policyExpanded by remember { mutableStateOf(false) }

    val types = listOf("DOMAIN-SUFFIX", "DOMAIN", "DOMAIN-KEYWORD", "IP-CIDR", "IP-CIDR6", "DST-PORT")

    val computedContent = if (mode == "raw") {
        rawContent.trim()
    } else {
        val p = payload.trim()
        if (p.isEmpty()) ""
        else if (ruleType == "IP-CIDR" || ruleType == "IP-CIDR6") "$ruleType,$p,$policy,no-resolve"
        else "$ruleType,$p,$policy"
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (initial == null) "新增自定义规则" else "编辑自定义规则") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                BeSegmentedBar(
                    options = listOf("visual" to "可视化", "raw" to "表达式"),
                    selectedKey = mode,
                    onSelect = { next ->
                        if (next == "raw" && rawContent.isBlank() && computedContent.isNotBlank()) {
                            rawContent = computedContent
                        }
                        mode = next
                    },
                )

                if (mode == "visual") {
                    ExposedDropdownMenuBox(
                        expanded = typeExpanded,
                        onExpandedChange = { typeExpanded = it },
                    ) {
                        OutlinedTextField(
                            value = ruleType,
                            onValueChange = {},
                            readOnly = true,
                            label = { Text("匹配类型") },
                            trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(expanded = typeExpanded) },
                            modifier = Modifier.menuAnchor().fillMaxWidth(),
                        )
                        ExposedDropdownMenu(expanded = typeExpanded, onDismissRequest = { typeExpanded = false }) {
                            types.forEach { t ->
                                DropdownMenuItem(text = { Text(t) }, onClick = { ruleType = t; typeExpanded = false })
                            }
                        }
                    }
                    OutlinedTextField(
                        value = payload,
                        onValueChange = { payload = it },
                        label = { Text("匹配目标（如 example.com 或 10.0.0.0/8）") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    ExposedDropdownMenuBox(
                        expanded = policyExpanded,
                        onExpandedChange = { policyExpanded = it },
                    ) {
                        OutlinedTextField(
                            value = policy,
                            onValueChange = {},
                            readOnly = true,
                            label = { Text("出站策略") },
                            trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(expanded = policyExpanded) },
                            modifier = Modifier.menuAnchor().fillMaxWidth(),
                        )
                        ExposedDropdownMenu(expanded = policyExpanded, onDismissRequest = { policyExpanded = false }) {
                            policies.forEach { p ->
                                DropdownMenuItem(text = { Text(p) }, onClick = { policy = p; policyExpanded = false })
                            }
                        }
                    }
                } else {
                    OutlinedTextField(
                        value = rawContent,
                        onValueChange = { rawContent = it },
                        label = { Text("Mihomo 规则表达式") },
                        placeholder = { Text("DOMAIN-SUFFIX,example.com,DIRECT") },
                        maxLines = 3,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }

                BeSegmentedBar(
                    options = listOf("before" to "前置（优先）", "after" to "后置（兜底前）"),
                    selectedKey = placement,
                    onSelect = { placement = it },
                )

                OutlinedTextField(
                    value = note,
                    onValueChange = { note = it },
                    label = { Text("备注（可选）") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        },
        confirmButton = {
            TextButton(
                enabled = computedContent.isNotBlank(),
                onClick = { onSave(computedContent, placement, note.trim()) },
            ) { Text("保存并生效") }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("取消") }
        },
    )
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun RuleSetEditorDialog(
    initial: RuleSetItem?,
    policies: List<String>,
    onDismiss: () -> Unit,
    onSave: (RuleSetItem) -> Unit,
) {
    var name by remember { mutableStateOf(initial?.name ?: "") }
    var url by remember { mutableStateOf(initial?.url ?: "") }
    var policy by remember { mutableStateOf(initial?.policy?.ifBlank { null } ?: policies.firstOrNull() ?: "🚀 节点选择") }
    var behavior by remember { mutableStateOf(initial?.behavior ?: "classical") }
    var format by remember { mutableStateOf(initial?.format ?: "text") }
    var policyExpanded by remember { mutableStateOf(false) }

    val invalidMrsClassical = format == "mrs" && behavior == "classical"

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (initial == null) "新增规则集" else "编辑规则集") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                OutlinedTextField(
                    value = name,
                    onValueChange = { name = it },
                    label = { Text("名称") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    value = url,
                    onValueChange = { url = it },
                    label = { Text("远端规则集 URL") },
                    maxLines = 3,
                    modifier = Modifier.fillMaxWidth(),
                )
                ExposedDropdownMenuBox(
                    expanded = policyExpanded,
                    onExpandedChange = { policyExpanded = it },
                ) {
                    OutlinedTextField(
                        value = policy,
                        onValueChange = {},
                        readOnly = true,
                        label = { Text("匹配策略") },
                        trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(expanded = policyExpanded) },
                        modifier = Modifier.menuAnchor().fillMaxWidth(),
                    )
                    ExposedDropdownMenu(expanded = policyExpanded, onDismissRequest = { policyExpanded = false }) {
                        policies.forEach { p ->
                            DropdownMenuItem(text = { Text(p) }, onClick = { policy = p; policyExpanded = false })
                        }
                    }
                }
                BeSegmentedBar(
                    options = listOf("classical" to "classical", "domain" to "domain", "ipcidr" to "ipcidr"),
                    selectedKey = behavior,
                    onSelect = { behavior = it },
                )
                BeSegmentedBar(
                    options = listOf("text" to "text", "yaml" to "yaml", "mrs" to "mrs"),
                    selectedKey = format,
                    onSelect = { format = it },
                )
                if (invalidMrsClassical) {
                    Text("mrs 二进制格式不支持 classical，请切换为 domain 或 ipcidr。", color = LocalBeColors.current.red, fontSize = 12.sp)
                }
            }
        },
        confirmButton = {
            TextButton(
                enabled = name.isNotBlank() && url.isNotBlank() && !invalidMrsClassical,
                onClick = {
                    onSave(
                        RuleSetItem(
                            id = initial?.id ?: "",
                            name = name.trim(),
                            url = url.trim(),
                            policy = policy,
                            enabled = initial?.enabled ?: true,
                            interval = initial?.interval ?: 86400,
                            behavior = behavior,
                            format = format,
                        )
                    )
                },
            ) { Text("保存") }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("取消") }
        },
    )
}
