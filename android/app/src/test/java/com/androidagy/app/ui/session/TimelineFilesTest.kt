package com.androidagy.app.ui.session

import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import org.junit.Assert.assertEquals
import org.junit.Test

class TimelineFilesTest {
    @Test
    fun readsMarkdownAndBareFileLinksAndDeduplicates() {
        val event = event(Wire.TEXT_DELTA).copy(text =
            "[日志](file:///D:/Project/build%20log.txt) `file:///D:/Project/build%20log.txt` " +
                "以及 <file:///home/agent/results/picture.png>。 file://other-host/private.txt")
        assertEquals(listOf("D:/Project/build log.txt", "/home/agent/results/picture.png"), timelineFilePaths(event))
    }

    @Test
    fun readsWorkspacePathOnlyForWriterTool() {
        val data = ProtocolJson.parseToJsonElement("""{"name":"write_file","rawInput":{"file_path":"images/generated.png"}}""")
        val writer = event(Wire.TOOL_CALL).copy(data = data, status = "completed")
        assertEquals(listOf("images/generated.png"), timelineFilePaths(writer))
        assertEquals(emptyList<String>(), timelineFilePaths(writer.copy(status = "pending")))
        val reader = writer.copy(data = ProtocolJson.parseToJsonElement(
            """{"name":"read_file","rawInput":{"path":"images/generated.png"}}"""))
        assertEquals(emptyList<String>(), timelineFilePaths(reader))
    }

    @Test
    fun acceptsStructuredDesktopToolArguments() {
        val data = ProtocolJson.parseToJsonElement("""{"Path":"D:/Project/截图.png","Content":"…"}""")
        assertEquals(listOf("D:/Project/截图.png"), timelineFilePaths(event(Wire.TOOL_CALL).copy(title = "write_to_file", data = data)))
    }

    private fun event(type: String) = TimelineEvent(type = type, sessionId = "session", engine = Wire.ACP)
}
