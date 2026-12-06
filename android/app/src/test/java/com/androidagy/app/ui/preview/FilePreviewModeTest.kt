package com.androidagy.app.ui.preview

import org.junit.Assert.assertEquals
import org.junit.Test

class FilePreviewModeTest {
    @Test
    fun detectsImagesByMimeTypeAndExtension() {
        assertEquals(FilePreviewMode.IMAGE, classifyFilePreview("photo", "image/avif", 500_000))
        assertEquals(FilePreviewMode.IMAGE, classifyFilePreview("photo.WEBP", "application/octet-stream", 500_000))
    }

    @Test
    fun detectsPdfByMimeTypeAndExtension() {
        assertEquals(FilePreviewMode.PDF, classifyFilePreview("document", "application/pdf", 500_000))
        assertEquals(FilePreviewMode.PDF, classifyFilePreview("document.PDF", "application/octet-stream", 500_000))
    }

    @Test
    fun preservesMarkdownWhenReportedAsPlainText() {
        assertEquals(FilePreviewMode.MARKDOWN, classifyFilePreview("README", "text/markdown; charset=utf-8", 100))
        assertEquals(FilePreviewMode.MARKDOWN, classifyFilePreview("readme.Markdown", "text/plain", 100))
    }

    @Test
    fun detectsDeclaredTextAndCommonSourceFiles() {
        assertEquals(FilePreviewMode.TEXT, classifyFilePreview("response", "application/json; charset=UTF-8", 500_000))
        assertEquals(FilePreviewMode.TEXT, classifyFilePreview("build.gradle.kts", "application/octet-stream", 500_000))
        assertEquals(FilePreviewMode.TEXT, classifyFilePreview(".gitignore", "application/octet-stream", 500_000))
        assertEquals(FilePreviewMode.TEXT, classifyFilePreview("input.CSV", "", 500_000))
    }

    @Test
    fun sniffsSmallUnknownFilesAndRejectsUnsupportedBinary() {
        assertEquals(FilePreviewMode.TEXT, classifyFilePreview("Makefile", "", 256 * 1024L) { false })
        assertEquals(FilePreviewMode.UNSUPPORTED, classifyFilePreview("archive.zip", "application/zip", 4) { true })
        assertEquals(FilePreviewMode.UNSUPPORTED, classifyFilePreview("unknown", "", 256 * 1024L + 1) {
            error("Large unknown files must not be sniffed")
        })
    }
}
