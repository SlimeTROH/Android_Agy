package com.androidagy.app.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp
import com.androidagy.app.ui.settings.ThemeChoice

private val DarkScheme = darkColorScheme(
    primary = Color(0xFF7FA3FF),
    onPrimary = Color(0xFF0A1B47),
    primaryContainer = Color(0xFF1C2E5C),
    onPrimaryContainer = Color(0xFFDCE6FF),
    secondary = Color(0xFF4CD4B8),
    onSecondary = Color(0xFF033027),
    secondaryContainer = Color(0xFF103A33),
    onSecondaryContainer = Color(0xFFBDF5E8),
    tertiary = Color(0xFFF6BD60),
    onTertiary = Color(0xFF3E2600),
    tertiaryContainer = Color(0xFF493210),
    onTertiaryContainer = Color(0xFFFFE0B2),
    background = Color(0xFF0B0E14),
    onBackground = Color(0xFFE9EDF7),
    surface = Color(0xFF0B0E14),
    onSurface = Color(0xFFE9EDF7),
    surfaceContainerLowest = Color(0xFF07090D),
    surfaceContainerLow = Color(0xFF121620),
    surfaceContainer = Color(0xFF171C28),
    surfaceContainerHigh = Color(0xFF1F2636),
    surfaceContainerHighest = Color(0xFF283145),
    surfaceVariant = Color(0xFF232B3B),
    onSurfaceVariant = Color(0xFF98A3BA),
    outline = Color(0xFF5D6880),
    outlineVariant = Color(0xFF222A3A),
    error = Color(0xFFFF8F85),
    onError = Color(0xFF561215),
    errorContainer = Color(0xFF591B1F),
    onErrorContainer = Color(0xFFFFDAD6),
)

private val LightScheme = lightColorScheme(
    primary = Color(0xFF2F54EB),
    onPrimary = Color.White,
    primaryContainer = Color(0xFFE2E9FF),
    onPrimaryContainer = Color(0xFF0E205E),
    secondary = Color(0xFF0E8A72),
    onSecondary = Color.White,
    secondaryContainer = Color(0xFFD2F4EC),
    onSecondaryContainer = Color(0xFF05382E),
    tertiary = Color(0xFFB4690E),
    onTertiary = Color.White,
    tertiaryContainer = Color(0xFFFFE5C2),
    onTertiaryContainer = Color(0xFF3F2200),
    background = Color(0xFFF5F6FA),
    onBackground = Color(0xFF131826),
    surface = Color(0xFFF5F6FA),
    onSurface = Color(0xFF131826),
    surfaceContainerLowest = Color(0xFFFFFFFF),
    surfaceContainerLow = Color(0xFFFFFFFF),
    surfaceContainer = Color(0xFFECEFF6),
    surfaceContainerHigh = Color(0xFFE3E8F2),
    surfaceContainerHighest = Color(0xFFD8DFEC),
    surfaceVariant = Color(0xFFE5EAF4),
    onSurfaceVariant = Color(0xFF5A657D),
    outline = Color(0xFF7B87A0),
    outlineVariant = Color(0xFFE2E6F0),
    error = Color(0xFFD12D3C),
    onError = Color.White,
    errorContainer = Color(0xFFFFE2E5),
    onErrorContainer = Color(0xFF520E15),
)

private val AgyTypography = Typography(
    headlineSmall = TextStyle(
        fontSize = 21.sp,
        lineHeight = 27.sp,
        fontWeight = FontWeight.SemiBold,
        letterSpacing = (-0.2).sp,
    ),
    titleLarge = TextStyle(
        fontSize = 19.sp,
        lineHeight = 25.sp,
        fontWeight = FontWeight.SemiBold,
        letterSpacing = (-0.15).sp,
    ),
    titleMedium = TextStyle(
        fontSize = 15.5.sp,
        lineHeight = 21.sp,
        fontWeight = FontWeight.SemiBold,
    ),
    titleSmall = TextStyle(
        fontSize = 14.sp,
        lineHeight = 19.sp,
        fontWeight = FontWeight.Medium,
    ),
    bodyLarge = TextStyle(
        fontSize = 15.sp,
        lineHeight = 22.sp,
        fontWeight = FontWeight.Normal,
    ),
    bodyMedium = TextStyle(
        fontSize = 14.sp,
        lineHeight = 20.sp,
        fontWeight = FontWeight.Normal,
    ),
    bodySmall = TextStyle(
        fontSize = 12.sp,
        lineHeight = 16.sp,
        fontWeight = FontWeight.Normal,
    ),
    labelLarge = TextStyle(
        fontSize = 13.sp,
        lineHeight = 18.sp,
        fontWeight = FontWeight.Medium,
    ),
    labelMedium = TextStyle(
        fontSize = 11.5.sp,
        lineHeight = 15.sp,
        fontWeight = FontWeight.Medium,
    ),
    labelSmall = TextStyle(
        fontSize = 10.5.sp,
        lineHeight = 14.sp,
        fontWeight = FontWeight.Medium,
    ),
)

@Composable
fun darkTheme(choice: ThemeChoice): Boolean = when (choice) {
    ThemeChoice.System -> isSystemInDarkTheme()
    ThemeChoice.Dark -> true
    ThemeChoice.Light -> false
}

@Composable
fun AgyTheme(dark: Boolean, content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = if (dark) DarkScheme else LightScheme,
        typography = AgyTypography,
        content = content,
    )
}
