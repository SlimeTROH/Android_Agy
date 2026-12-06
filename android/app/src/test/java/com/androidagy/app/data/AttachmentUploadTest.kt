package com.androidagy.app.data

import com.androidagy.app.data.network.ATTACHMENT_SIZE_ERROR
import com.androidagy.app.data.network.AttachmentUploadBody
import com.androidagy.app.data.network.UploadSource
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.SessionCreate
import com.androidagy.app.data.protocol.SessionSend
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.TimelineCoalescer
import java.io.IOException
import java.io.InputStream
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import okio.Buffer
import okio.blackholeSink
import okio.buffer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Test

class AttachmentUploadTest {
    @Test
    fun streamsOriginalBytesAndProgress() {
        val bytes = "排查日志\n".toByteArray()
        val progress = mutableListOf<Pair<Long, Long?>>()
        val source = UploadSource("日志.txt", "text/plain", bytes.size.toLong()) { bytes.inputStream() }
        val body = AttachmentUploadBody(source) { sent, total -> progress += sent to total }
        val sink = Buffer()
        body.writeTo(sink)

        assertArrayEquals(bytes, sink.readByteArray())
        assertEquals(listOf(0L to source.size, source.size!! to source.size), progress)
    }

    @Test
    fun rejectsKnownOversizeBeforeOpeningAndBoundsUnknownStreams() {
        var opened = false
        val large = UploadSource("large.dat", "application/octet-stream", Wire.MAX_ATTACHMENT_BYTES + 1) {
            opened = true
            ByteArray(0).inputStream()
        }
        val metadataError = assertThrows(IOException::class.java) { AttachmentUploadBody(large) { _, _ -> } }
        assertFalse(opened)
        assertEquals(ATTACHMENT_SIZE_ERROR, metadataError.message)

        var sent = 0L
        val body = AttachmentUploadBody(large.copy(size = null, open = { repeating(Wire.MAX_ATTACHMENT_BYTES + 1) })) { bytes, _ ->
            sent = bytes
        }
        val streamError = blackholeSink().buffer().use { sink ->
            assertThrows(IOException::class.java) { body.writeTo(sink) }
        }
        assertEquals(ATTACHMENT_SIZE_ERROR, streamError.message)
        assertEquals(Wire.MAX_ATTACHMENT_BYTES, sent)
    }

    @Test
    fun attachmentOnlyRequestAndUserTimelineRoundTrip() {
        val ref = AttachmentRef("attachment-1", "图.png", "image/png", 9L, "image")
        val send = SessionSend("", listOf(ref))
        val create = SessionCreate(engine = Wire.ACP, prompt = "读图", attachments = listOf(ref))
        assertEquals(send, ProtocolJson.decodeFromString<SessionSend>(ProtocolJson.encodeToString(send)))
        assertEquals(create, ProtocolJson.decodeFromString<SessionCreate>(ProtocolJson.encodeToString(create)))

        val event = ProtocolJson.decodeFromString<TimelineEvent>("""{
            "type":"user_message","sessionId":"a1","engine":"acp",
            "data":{"attachments":[{"id":"attachment-1","name":"图.png","mimeType":"image/png","size":9,"kind":"image",
                "localPath":"D:/workspace/.androidagy-uploads/a1/图.png"}, {"bad":true}]}
            }""")
        val turnEnd = TimelineEvent(Wire.DONE, "a1", Wire.ACP)
        val saved = TimelineCoalescer.reduce(listOf(event, turnEnd)).timeline.first()
        assertEquals(listOf(ref.copy(localPath = "D:/workspace/.androidagy-uploads/a1/图.png")), saved.attachments)
    }

    private fun repeating(length: Long): InputStream = object : InputStream() {
        private var remaining = length

        override fun read(): Int {
            if (remaining == 0L) return -1
            remaining--
            return 0
        }

        override fun read(bytes: ByteArray, offset: Int, length: Int): Int {
            if (remaining == 0L) return -1
            val available = minOf(remaining, length.toLong()).toInt()
            bytes.fill(0, offset, offset + available)
            remaining -= available
            return available
        }
    }
}
