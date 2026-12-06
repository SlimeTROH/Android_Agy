package com.androidagy.app

import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.cleanUserPrompt
import com.androidagy.app.ui.session.isVisibleInTimeline
import com.androidagy.app.ui.session.summarizeErrorDetail
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class TimelineCleanupTest {
    @Test
    fun extractsUserRequestBeforeTrailingMetadata() {
        val prompt = """
            <USER_REQUEST>
              Please add a regression test.
            </USER_REQUEST>
            <ADDITIONAL_METADATA>
            Workspace: sample
            </ADDITIONAL_METADATA>
            <USER_SETTINGS_CHANGE>Mode: plan</USER_SETTINGS_CHANGE>
        """.trimIndent()

        assertEquals("Please add a regression test.", prompt.cleanUserPrompt())
    }

    @Test
    fun extractsUserRequestAfterLeadingMetadata() {
        val prompt = """
            <ADDITIONAL_METADATA>Workspace: sample</ADDITIONAL_METADATA>
            <USER_REQUEST>Explain the change.</USER_REQUEST>
        """.trimIndent()

        assertEquals("Explain the change.", prompt.cleanUserPrompt())
    }

    @Test
    fun removesStandaloneMultilineMetadataBlocks() {
        val prompt = """
            <ADDITIONAL_METADATA>
            Workspace: sample
            </ADDITIONAL_METADATA>
            <USER_SETTINGS_CHANGE>
            Mode: plan
            </USER_SETTINGS_CHANGE>
            <SYSTEM_MESSAGE>
            Internal instructions
            </SYSTEM_MESSAGE>
            <CONTEXT_SUMMARY>
            Earlier conversation
            </CONTEXT_SUMMARY>
            Keep this request.
        """.trimIndent()

        assertEquals("Keep this request.", prompt.cleanUserPrompt())
    }

    @Test
    fun keepsPlainUserText() {
        val prompt = "Summarize these results.\nInclude the test count."

        assertEquals(prompt, prompt.cleanUserPrompt())
    }

    @Test
    fun removesLegacyAttachmentPayloadFromWrappedAndImageOnlyPrompts() {
        val tail = """AndroidAgy attachments (saved on this PC):
            |{"attachments":[{"id":"image-1","name":"image.png"}]}""".trimMargin()

        assertEquals("你好", "<USER_REQUEST>你好\n\n$tail\n</USER_REQUEST>".cleanUserPrompt())
        assertEquals("", "<USER_REQUEST>\n$tail\n</USER_REQUEST>".cleanUserPrompt())
        assertEquals("你好", "你好\n\n$tail".cleanUserPrompt())
    }

    @Test
    fun hidesDesktopAttachmentPathsInWrappedAndAttachmentOnlyPrompts() {
        val refs = "[附件: report.pdf] D:\\test workspace\\report.pdf\n[附件: notes.txt] /tmp/notes.txt"

        assertEquals("Read these.", "<USER_REQUEST>\nRead these.\n\n$refs\n</USER_REQUEST>".cleanUserPrompt())
        assertEquals("", "\n$refs".cleanUserPrompt())
        assertEquals("[附件: report.pdf] unavailable", "[附件: report.pdf] unavailable".cleanUserPrompt())
    }

    @Test
    fun hidesUsageUpdatesAndUntitledStatusChanges() {
        assertFalse(event(Wire.USAGE_UPDATE, title = "Usage").isVisibleInTimeline())
        for (title in listOf(null, "", " \n ")) {
            assertFalse(event(Wire.STATUS_CHANGE, title).isVisibleInTimeline())
        }
    }

    @Test
    fun keepsTitledStatusChangesAndConversationEvents() {
        assertTrue(event(Wire.STATUS_CHANGE, title = "Waiting for input").isVisibleInTimeline())
        for (type in listOf(Wire.USER_MESSAGE, Wire.TEXT_DELTA, Wire.DONE)) {
            assertTrue(event(type).isVisibleInTimeline())
        }
    }

    @Test
    fun summarizesJsonErrorsAndMessages() {
        assertEquals("MCP connection lost", summarizeErrorDetail(
            """ {"error":"MCP\nconnection\tlost","message":"other message","code":502}""",
        ))
        assertEquals("Tool unavailable", summarizeErrorDetail(
            """ {"error":false,"message":"  Tool   unavailable  "}""",
        ))
    }

    @Test
    fun summarizesMultilineErrorFromFirstNonBlankLine() {
        assertEquals(
            "Request failed",
            summarizeErrorDetail("\n \n  Request\t failed  \r\n    at plugins.mcp.connect\n    at runtime.dispatch"),
        )
        assertEquals("{broken JSON", summarizeErrorDetail("\n{broken JSON\nstack trace"))
    }

    @Test
    fun boundsThePreviewOfA29KilobyteError() {
        val raw = """{"error":"MCP failure: ${"x".repeat(29 * 1024)}"}"""
        val preview = summarizeErrorDetail(raw)

        assertTrue(preview.startsWith("MCP failure: "))
        assertTrue(preview.endsWith("…"))
        assertTrue(preview.length < 512)
    }

    private fun event(type: String, title: String? = null) =
        TimelineEvent(type = type, sessionId = "session", engine = Wire.ACP, title = title)
}
