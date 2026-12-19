package com.egresscope.android.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color

@Immutable
data class BeUiColors(
    val background: Color,
    val surface: Color,
    val surfaceInset: Color,
    val border: Color,
    val divider: Color,
    val primaryText: Color,
    val secondaryText: Color,
    val accent: Color,
    val green: Color,
    val orange: Color,
    val red: Color,
    val isDark: Boolean,
)

private val DarkBeColors = BeUiColors(
    background = Color(0xFF0E0F12),
    surface = Color(0xFF16181D),
    surfaceInset = Color(0xFF1D2027),
    border = Color(0xFF272B35),
    divider = Color(0xFF232731),
    primaryText = Color(0xFFF3F4F6),
    secondaryText = Color(0xFF9CA3AF),
    accent = Color(0xFF3B82F6),
    green = Color(0xFF22C55E),
    orange = Color(0xFFF59E0B),
    red = Color(0xFFEF4444),
    isDark = true,
)

private val LightBeColors = BeUiColors(
    background = Color(0xFFF6F6F8),
    surface = Color(0xFFFFFFFF),
    surfaceInset = Color(0xFFF0F2F5),
    border = Color(0xFFE2E5EC),
    divider = Color(0xFFE8EBF0),
    primaryText = Color(0xFF111827),
    secondaryText = Color(0xFF6B7280),
    accent = Color(0xFF2563EB),
    green = Color(0xFF16A34A),
    orange = Color(0xFFD97706),
    red = Color(0xFFDC2626),
    isDark = false,
)

val LocalBeColors = staticCompositionLocalOf { DarkBeColors }

@Composable
fun EgresscopeTheme(
    darkTheme: Boolean = isSystemInDarkTheme(),
    content: @Composable () -> Unit,
) {
    val beColors = if (darkTheme) DarkBeColors else LightBeColors
    val m3Scheme = if (darkTheme) {
        darkColorScheme(
            primary = beColors.accent,
            onPrimary = Color.White,
            background = beColors.background,
            onBackground = beColors.primaryText,
            surface = beColors.surface,
            onSurface = beColors.primaryText,
            surfaceVariant = beColors.surfaceInset,
            onSurfaceVariant = beColors.secondaryText,
            outline = beColors.border,
            error = beColors.red,
        )
    } else {
        lightColorScheme(
            primary = beColors.accent,
            onPrimary = Color.White,
            background = beColors.background,
            onBackground = beColors.primaryText,
            surface = beColors.surface,
            onSurface = beColors.primaryText,
            surfaceVariant = beColors.surfaceInset,
            onSurfaceVariant = beColors.secondaryText,
            outline = beColors.border,
            error = beColors.red,
        )
    }

    CompositionLocalProvider(LocalBeColors provides beColors) {
        MaterialTheme(
            colorScheme = m3Scheme,
            content = content,
        )
    }
}
