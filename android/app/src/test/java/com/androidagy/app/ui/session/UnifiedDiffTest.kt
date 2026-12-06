package com.androidagy.app.ui.session

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class UnifiedDiffTest {
    @Test
    fun nativeReplacementRetainsCommonLinesAndRecognizesFilePath() {
        val nativeDiff = buildJsonObject {
            put("type", "diff")
            put("path", "test.txt")
            put("oldText", "before\nkeep\nold end\n")
            put("newText", "after\nkeep\nnew end\n")
        }
        val diff = requireNotNull(readDiff(null, nativeDiff))

        assertEquals("test.txt", diff.path)
        assertEquals(2, diff.added)
        assertEquals(2, diff.removed)
        assertTrue(diff.lines.contains(DiffLine(" keep", DiffTone.Context)))
        assertTrue(diff.lines.contains(DiffLine("@@ -1,3 +1,3 @@", DiffTone.Header)))
    }

    @Test
    fun preformattedPatchKeepsHeadersOutOfChangeCounts() {
        val patch = "--- a/file\n+++ b/file\n@@ -1 +1 @@\n--- removed\n+++ added\n"
        val diff = requireNotNull(readDiff(patch, null))

        assertEquals(1, diff.added)
        assertEquals(1, diff.removed)
        assertEquals(DiffTone.Header, diff.lines.first().tone)
        assertEquals(DiffTone.Addition, diff.lines.last().tone)
    }

    @Test
    fun fileCreationShowsMissingFinalNewline() {
        val nativeDiff = buildJsonObject {
            put("path", "new.txt")
            put("newText", "created")
        }
        val diff = requireNotNull(readDiff(null, nativeDiff))

        assertEquals(1, diff.added)
        assertEquals(0, diff.removed)
        assertTrue(diff.text.startsWith("--- /dev/null\n+++ new.txt\n@@ -0,0 +1,1 @@"))
        assertTrue(diff.text.endsWith("\\ No newline at end of file"))
    }
}
