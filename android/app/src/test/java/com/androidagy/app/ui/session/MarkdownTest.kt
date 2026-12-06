package com.androidagy.app.ui.session

import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.ui.text.font.FontFamily
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class MarkdownTest {
    @Test
    fun inlineCodeTintLetsSelectionShowThroughInBothThemes() {
        for (colors in listOf(lightColorScheme(), darkColorScheme())) {
            val style = inlineCodeStyle(colors)
            assertTrue(style.background.alpha in 0.15f..0.17f)
            assertEquals(colors.onSecondaryContainer, style.color)
            assertEquals(FontFamily.Monospace, style.fontFamily)
        }
    }
}
