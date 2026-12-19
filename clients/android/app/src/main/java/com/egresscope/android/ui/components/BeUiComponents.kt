package com.egresscope.android.ui.components

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.egresscope.android.ui.theme.LocalBeColors
import java.util.Locale
import kotlin.math.ln
import kotlin.math.pow

@Composable
fun BeCard(
    modifier: Modifier = Modifier,
    padding: PaddingValues = PaddingValues(horizontal = 12.dp, vertical = 10.dp),
    content: @Composable ColumnScope.() -> Unit,
) {
    val c = LocalBeColors.current
    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(11.dp),
        color = c.surface,
        border = BorderStroke(1.dp, c.border),
        tonalElevation = 0.dp,
        shadowElevation = 0.dp,
    ) {
        Column(modifier = Modifier.padding(padding), content = content)
    }
}

@Composable
fun BeStatusPill(
    label: String,
    tone: Color,
    modifier: Modifier = Modifier,
    showDot: Boolean = false,
) {
    Row(
        modifier = modifier
            .clip(CircleShape)
            .background(tone.copy(alpha = 0.14f))
            .border(1.dp, tone.copy(alpha = 0.28f), CircleShape)
            .padding(horizontal = 7.dp, vertical = 2.5.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (showDot) {
            Box(
                modifier = Modifier
                    .size(5.dp)
                    .clip(CircleShape)
                    .background(tone)
            )
        }
        Text(
            text = label,
            color = tone,
            fontSize = 10.5.sp,
            fontWeight = FontWeight.Medium,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
fun BeSegmentedBar(
    options: List<Pair<String, String>>,
    selectedKey: String,
    onSelect: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalBeColors.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(9.dp))
            .background(c.surfaceInset)
            .border(1.dp, c.border, RoundedCornerShape(9.dp))
            .padding(2.dp),
        horizontalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        options.forEach { (key, label) ->
            val selected = key == selectedKey
            Box(
                modifier = Modifier
                    .weight(1f)
                    .clip(RoundedCornerShape(7.dp))
                    .background(if (selected) c.accent else Color.Transparent)
                    .clickable { onSelect(key) }
                    .padding(vertical = 6.dp, horizontal = 6.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = label,
                    color = if (selected) Color.White else c.secondaryText,
                    fontSize = 12.sp,
                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

@Composable
fun BePrimaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    tone: Color? = null,
) {
    val c = LocalBeColors.current
    Button(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.defaultMinSize(minWidth = 1.dp, minHeight = 34.dp),
        shape = RoundedCornerShape(9.dp),
        colors = ButtonDefaults.buttonColors(
            containerColor = tone ?: c.accent,
            contentColor = Color.White,
        ),
        contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
        elevation = ButtonDefaults.buttonElevation(0.dp, 0.dp, 0.dp),
    ) {
        Text(text = text, fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, maxLines = 1)
    }
}

@Composable
fun BeSecondaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    destructive: Boolean = false,
) {
    val c = LocalBeColors.current
    val fg = if (destructive) c.red else c.primaryText
    OutlinedButton(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.defaultMinSize(minWidth = 1.dp, minHeight = 34.dp),
        shape = RoundedCornerShape(9.dp),
        border = BorderStroke(1.dp, if (destructive) c.red.copy(alpha = 0.4f) else c.border),
        colors = ButtonDefaults.outlinedButtonColors(contentColor = fg),
        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
    ) {
        Text(text = text, fontSize = 12.sp, fontWeight = FontWeight.Medium, maxLines = 1)
    }
}

fun formatBytes(bytes: Long): String {
    if (bytes <= 0L) return "0 B"
    val units = arrayOf("B", "KB", "MB", "GB", "TB")
    val exp = (ln(bytes.toDouble()) / ln(1024.0)).toInt().coerceIn(0, units.lastIndex)
    val value = bytes / 1024.0.pow(exp.toDouble())
    return if (exp == 0) "$bytes B" else String.format(Locale.US, "%.1f %s", value, units[exp])
}

fun formatSpeed(bytesPerSec: Long): String = "${formatBytes(bytesPerSec)}/s"

object QuickRuleHelper {
    private val multiPartTLDs = setOf(
        "co.uk", "org.uk", "ac.uk", "com.cn", "net.cn", "org.cn", "gov.cn", "edu.cn",
        "com.hk", "com.tw", "co.jp", "ne.jp", "or.jp", "com.au", "com.sg", "com.br",
    )

    fun isIPAddress(host: String): Boolean {
        val h = host.trim().removePrefix("[").removeSuffix("]")
        if (h.isEmpty()) return false
        if (h.contains(':')) return true
        val parts = h.split('.')
        if (parts.size != 4) return false
        return parts.all { p -> p.toIntOrNull()?.let { it in 0..255 } == true }
    }

    fun suggestedRootDomain(host: String): String {
        val clean = host.trim().lowercase(Locale.US).trimEnd('.')
        if (clean.isEmpty() || isIPAddress(clean)) return clean
        val labels = clean.split('.').filter { it.isNotEmpty() }
        if (labels.size <= 2) return clean
        val lastTwo = "${labels[labels.size - 2]}.${labels[labels.size - 1]}"
        return if (multiPartTLDs.contains(lastTwo) && labels.size >= 3) {
            "${labels[labels.size - 3]}.$lastTwo"
        } else {
            lastTwo
        }
    }

    fun buildRuleExpression(host: String, destinationIP: String, policy: String, exactDomain: Boolean = false): String? {
        val cleanHost = host.trim()
        val cleanIP = destinationIP.trim()
        return when {
            cleanHost.isNotEmpty() && !isIPAddress(cleanHost) -> {
                if (exactDomain) "DOMAIN,$cleanHost,$policy"
                else "DOMAIN-SUFFIX,${suggestedRootDomain(cleanHost)},$policy"
            }
            cleanIP.isNotEmpty() -> {
                val cidr = if (cleanIP.contains(':')) "$cleanIP/128" else "$cleanIP/32"
                val type = if (cleanIP.contains(':')) "IP-CIDR6" else "IP-CIDR"
                "$type,$cidr,$policy,no-resolve"
            }
            cleanHost.isNotEmpty() && isIPAddress(cleanHost) -> {
                val ip = cleanHost.removePrefix("[").removeSuffix("]")
                val cidr = if (ip.contains(':')) "$ip/128" else "$ip/32"
                val type = if (ip.contains(':')) "IP-CIDR6" else "IP-CIDR"
                "$type,$cidr,$policy,no-resolve"
            }
            else -> null
        }
    }
}
