package com.androidagy.app.data

import com.androidagy.app.data.network.RelayAddresses
import com.androidagy.app.data.network.TlsPinning
import com.androidagy.app.data.protocol.AskQuestionAnswer
import com.androidagy.app.data.protocol.Envelope
import com.androidagy.app.data.protocol.HostScreenshotRequest
import com.androidagy.app.data.protocol.HostScreenshotResponse
import com.androidagy.app.data.protocol.PairClaimRequest
import com.androidagy.app.data.protocol.PairQrParser
import com.androidagy.app.data.protocol.PermissionRespond
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.HostProfile
import java.net.URLEncoder
import java.util.Base64
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ProtocolTest {
    @Test
    fun decodesHostScreenshotAndOmitsDefaultCaptureOptions() {
        assertEquals("host.screenshot", Wire.HOST_SCREENSHOT)
        assertEquals("{}", ProtocolJson.encodeToString(HostScreenshotRequest()))
        assertEquals("""{"display":1}""", ProtocolJson.encodeToString(HostScreenshotRequest(display = 1)))

        val screenshot = ProtocolJson.decodeFromString<HostScreenshotResponse>(
            """{"mimeType":"image/jpeg","width":1600,"height":900,"display":1,"displayCount":2,
                "sizeBytes":3,"capturedAt":"2026-12-06T10:00:00Z","dataBase64":"AQID"}""",
        )
        assertEquals(HostScreenshotResponse("image/jpeg", 1600, 900, 1, 2, 3, "2026-12-06T10:00:00Z", "AQID"), screenshot)
    }

    @Test
    fun permissionResponsesCarryQuestionAnswersAndRemainCompatibleWithApprovals() {
        val response = PermissionRespond("desktop:trajectory:7", Wire.ALLOW_ONCE, listOf(
            AskQuestionAnswer(question = "Pick two", selectedOptionIds = listOf("a", "b"), writeInResponse = "Notes"),
            AskQuestionAnswer(question = "Optional", skipped = true),
        ), reason = "Context")
        val encoded = ProtocolJson.encodeToString(response)
        assertTrue(encoded.contains(""""selectedOptionIds":["a","b"]"""))
        assertTrue(encoded.contains(""""skipped":true"""))
        assertEquals(response, ProtocolJson.decodeFromString<PermissionRespond>(encoded))

        val legacy = """{"permissionId":"old","decision":"deny"}"""
        assertEquals(PermissionRespond("old", Wire.DENY), ProtocolJson.decodeFromString<PermissionRespond>(legacy))
        assertEquals(legacy, ProtocolJson.encodeToString(PermissionRespond("old", Wire.DENY)))
    }

    @Test
    fun envelopeParsesNewFieldsAndKeepsLongSequence() {
        val envelope = ProtocolJson.decodeFromString<Envelope>(
            """{"v":1,"type":"event","hostId":"h","sessionId":"s","method":"timeline.event","seq":9007199254740993,
                "future":1,"data":{"type":"tool_call","sessionId":"s","engine":"acp","toolCallId":"tool-1",
                "title":"修改文件","inputTokens":0,"stepIndex":7,"data":{"path":"D:/project/测试.kt"},"future":2}}""",
        )
        assertEquals(9007199254740993L, envelope.seq)
        val event = ProtocolJson.decodeFromJsonElement<TimelineEvent>(requireNotNull(envelope.data))
        assertEquals("修改文件", event.title)
        assertEquals(0L, event.inputTokens)
        assertEquals(7L, event.stepIndex)
        assertEquals(envelope, ProtocolJson.decodeFromString<Envelope>(ProtocolJson.encodeToString(envelope)))
        val serialized = ProtocolJson.parseToJsonElement(ProtocolJson.encodeToString(envelope)).jsonObject
        assertTrue(serialized.containsKey("v"))
        assertFalse(serialized.containsKey("id"))
        assertFalse(serialized.containsKey("error"))
        assertFalse(serialized.containsKey("future"))
    }

    @Test
    fun nullableOmissionsAndLeadingZeroesMatchGo() {
        val summary = ProtocolJson.decodeFromString<SessionSummary>("""{"id":"s","engine":"desktop","status":"idle"}""")
        assertNull(summary.updatedAt)
        assertFalse(summary.archived)
        assertEquals("""{"id":"s","engine":"desktop","status":"idle"}""", ProtocolJson.encodeToString(summary))
        assertEquals("""{"pairCode":"004219","deviceName":"小米"}""",
            ProtocolJson.encodeToString(PairClaimRequest(pairCode = "004219", deviceName = "小米")))
    }

    @Test
    fun uriAndJsonQrDecodeSamePayload() {
        val uri = "agy-pair://v1?relayUrl=http%3A%2F%2F192.168.1.9%3A8787&pairToken=a%2Bb_12&hostId=pc-1" +
            "&hostName=%E6%B5%8B%E8%AF%95+PC&expiresAt=2027-01-02T00%3A00%3A00Z"
        val decoded = PairQrParser.parse(uri)
        assertEquals(Wire.VERSION, decoded.v)
        assertEquals("http://192.168.1.9:8787", decoded.relayUrl)
        assertEquals("a+b_12", decoded.pairToken)
        assertEquals("测试 PC", decoded.hostName)
        assertEquals(decoded, PairQrParser.parse(ProtocolJson.encodeToString(decoded)))
        assertEquals(decoded, PairQrParser.parse(ProtocolJson.encodeToString(decoded).replace("}", ",\"future\":4}")))
        assertTrue(runCatching { PairQrParser.parse(uri.replace("//v1", "//v2")) }.isFailure)
        assertTrue(runCatching { PairQrParser.parse("$uri&hostId=dup") }.isFailure)
    }

    @Test
    fun cleartextAcceptsIpv4LiteralsAndLocalIpv6() {
        assertEquals("192.168.1.9", RelayAddresses.origin("http://192.168.1.9:8787").host)
        assertEquals("203.0.113.42", RelayAddresses.origin("http://203.0.113.42").host)
        assertEquals("203.0.113.42", RelayAddresses.socket("ws://203.0.113.42/ws/client").host)
        assertEquals("127.0.0.1", RelayAddresses.socket("ws://127.0.0.1:8787/ws/client").host)
        assertEquals("fd12::1", RelayAddresses.origin("http://[fd12::1]:8787").host)
        assertEquals("::1", RelayAddresses.socket("ws://[::1]/ws/client").host)
    }

    @Test
    fun publicNamesAndPublicIpv6RequireTls() {
        assertEquals("example.com", RelayAddresses.origin("https://example.com").host)
        assertEquals("example.com", RelayAddresses.socket("wss://example.com/ws/client").host)
        assertTrue(runCatching { RelayAddresses.origin("http://example.com") }.isFailure)
        assertTrue(runCatching { RelayAddresses.socket("ws://203.0.113.42.example.com/ws/client") }.isFailure)
        assertTrue(runCatching { RelayAddresses.origin("http://203.0.113.256") }.isFailure)
        assertTrue(runCatching { RelayAddresses.origin("http://[2606:4700::1111]") }.isFailure)
    }

    @Test
    fun pinnedQrAcceptsHttpsIpv4AndRetainsPinWithUriEncoding() {
        val pin = "sha256/" + Base64.getEncoder().encodeToString(ByteArray(32) { 0xff.toByte() })
        val encoded = URLEncoder.encode(pin, Charsets.UTF_8.name())
        val uri = "agy-pair://v1?relayUrl=https%3A%2F%2F192.0.2.1&pairToken=token&hostId=fixture" +
            "&expiresAt=2027-01-02T00%3A00%3A00Z&tlsPin=$encoded"
        val decoded = PairQrParser.parse(uri)
        assertEquals(pin, decoded.tlsPin)
        assertEquals(decoded, PairQrParser.parse(ProtocolJson.encodeToString(decoded)))
        assertTrue(RelayAddresses.origin(decoded.relayUrl, pin).isHttps)
        assertTrue(runCatching { PairQrParser.parse(uri.replace("https%3A", "http%3A")) }.isFailure)
    }

    @Test
    fun tlsPinsMustEncodeExactly32BytesInCanonicalBase64() {
        val good = "sha256/" + Base64.getEncoder().encodeToString(ByteArray(32) { 0xff.toByte() })
        TlsPinning.validate(good)
        for (invalid in listOf(good.dropLast(1), good.replace('/', '_'), "sha256/AAAA", "sha512/" + good.substring(7), " $good")) {
            assertTrue("accepted invalid pin $invalid", runCatching { TlsPinning.validate(invalid) }.isFailure)
        }
    }

    @Test
    fun storedProfileRetainsOptionalPinAndReadsLegacyPayload() {
        val legacy = ProtocolJson.decodeFromString<HostProfile>(
            """{"hostId":"fixture","name":"PC","relayUrl":"https://127.0.0.1","wsUrl":"wss://127.0.0.1/ws/client",
                "deviceId":"dev","expiresAt":"2027-01-02T00:00:00Z","token":"fixture-token"}""",
        )
        assertNull(legacy.tlsPin)
        val pinned = legacy.copy(tlsPin = "sha256/" + Base64.getEncoder().encodeToString(ByteArray(32)))
        assertTrue(pinned.tlsPinned)
        assertEquals(pinned, ProtocolJson.decodeFromString<HostProfile>(ProtocolJson.encodeToString(pinned)))
    }
}
