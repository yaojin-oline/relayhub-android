package com.relayhub.android.ui.theme

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color

// LianShu (联枢) Design System — Zinc + Precision Blue
val DarkBg = Color(0xFF09090B)
val DarkSurface = Color(0xFF111113)
val DarkSurfaceVariant = Color(0xFF18181B)
val DarkOutline = Color(0xFF27272A)
val DarkText = Color(0xFFF4F4F5)
val DarkMuted = Color(0xFFA1A1AA)
val DarkAccent = Color(0xFF60A5FA)
val DarkAccentContainer = Color(0xFF1E3A5F)

val LightBg = Color(0xFFFAFAFA)
val LightSurface = Color(0xFFFFFFFF)
val LightSurfaceVariant = Color(0xFFF4F4F5)
val LightOutline = Color(0xFFE4E4E7)
val LightText = Color(0xFF18181B)
val LightMuted = Color(0xFF52525B)
val LightAccent = Color(0xFF2563EB)
val LightAccentContainer = Color(0xFFDBEAFE)

val SemanticOk = Color(0xFF10B981)
val SemanticWarn = Color(0xFFF59E0B)
val SemanticDanger = Color(0xFFE11D48)

val ChartPalette = listOf(
    Color(0xFF60A5FA),
    Color(0xFF34D399),
    Color(0xFFFBBF24),
    Color(0xFFA78BFA),
    Color(0xFFF472B6),
    Color(0xFF22D3EE)
)

private val RelayDarkColorScheme = darkColorScheme(
    primary = DarkAccent,
    onPrimary = Color(0xFF09090B),
    primaryContainer = DarkAccentContainer,
    onPrimaryContainer = Color(0xFFDBEAFE),
    secondary = Color(0xFF34D399),
    onSecondary = Color(0xFF052E16),
    background = DarkBg,
    onBackground = DarkText,
    surface = DarkSurface,
    onSurface = DarkText,
    surfaceVariant = DarkSurfaceVariant,
    onSurfaceVariant = DarkMuted,
    outline = DarkOutline,
    outlineVariant = Color(0xFF27272A),
    error = SemanticDanger,
    onError = Color.White
)

private val RelayLightColorScheme = lightColorScheme(
    primary = LightAccent,
    onPrimary = Color.White,
    primaryContainer = LightAccentContainer,
    onPrimaryContainer = Color(0xFF1E3A8A),
    secondary = Color(0xFF059669),
    onSecondary = Color.White,
    background = LightBg,
    onBackground = LightText,
    surface = LightSurface,
    onSurface = LightText,
    surfaceVariant = LightSurfaceVariant,
    onSurfaceVariant = LightMuted,
    outline = LightOutline,
    outlineVariant = Color(0xFFE4E4E7),
    error = SemanticDanger,
    onError = Color.White
)

@Composable
fun RelayHubTheme(
    darkTheme: Boolean = true,
    content: @Composable () -> Unit
) {
    MaterialTheme(
        colorScheme = if (darkTheme) RelayDarkColorScheme else RelayLightColorScheme,
        content = content
    )
}
