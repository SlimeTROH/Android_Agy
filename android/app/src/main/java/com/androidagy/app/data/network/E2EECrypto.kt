package com.androidagy.app.data.network

import com.androidagy.app.data.protocol.Envelope
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.protocol.WireError
import java.io.IOException
import java.security.GeneralSecurityException
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.Mac
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement

@Serializable
internal data class EncryptedInner(
    val method: String,
    val sessionId: String? = null,
    val reqId: String? = null,
    val dir: String,
    val data: JsonElement? = null,
    val error: WireError? = null,
)

@Serializable
private data class EncryptedFrame(val v: Int, val n: String, val ct: String)

class E2EECrypto(key: String, private val hostId: String) {
    private val keyBytes = decodeKey(key)
    private val aesKey = SecretKeySpec(keyBytes, "AES")

    fun fingerprint(): String = sha256(keyBytes).take(4).joinToString("") { "%02X".format(it.toInt() and 255) }

    fun sessionBucket(realId: String?): String {
        if (realId.isNullOrEmpty()) return ""
        val mac = Mac.getInstance("HmacSHA256")
        mac.init(SecretKeySpec(keyBytes, "HmacSHA256"))
        return "b_" + encode(mac.doFinal("agy-e2ee-bucket-v1:$realId".utf8()).copyOf(16))
    }

    internal fun sealFrame(type: String, inner: EncryptedInner, nonce: ByteArray = newNonce()): Envelope {
        require(inner.dir == direction(type) && inner.method.isNotBlank() && (type == Wire.EVENT || !inner.reqId.isNullOrEmpty()))
        val outer = Envelope(v = Wire.VERSION, type = type, method = Wire.ENCRYPTED_FRAME,
            hostId = hostId, sessionId = sessionBucket(inner.sessionId).ifEmpty { null })
        val plain = ProtocolJson.encodeToString(inner).utf8()
        require(plain.size <= Wire.MAX_FRAME_BYTES * 3 / 4 - 8192) { "请求超过加密消息大小限制" }
        val ct = cipher(Cipher.ENCRYPT_MODE, nonce, frameAad(outer)).doFinal(plain)
        return outer.copy(data = ProtocolJson.encodeToJsonElement(EncryptedFrame(1, encode(nonce), encode(ct))))
    }

    internal fun openFrame(outer: Envelope, expectedReqId: String? = null): EncryptedInner = authenticate {
        require(outer.v == Wire.VERSION && outer.method == Wire.ENCRYPTED_FRAME && outer.hostId == hostId && outer.error == null)
        val sealed = ProtocolJson.decodeFromJsonElement<EncryptedFrame>(requireNotNull(outer.data))
        require(sealed.v == 1)
        val plain = cipher(Cipher.DECRYPT_MODE, decode(sealed.n), frameAad(outer)).doFinal(decode(sealed.ct))
        require(plain.size <= Wire.MAX_FRAME_BYTES * 3 / 4 - 8192)
        val inner = ProtocolJson.decodeFromString<EncryptedInner>(plain.toString(Charsets.UTF_8))
        require(inner.dir == direction(outer.type) && inner.method.isNotBlank() &&
            (outer.type == Wire.RESPONSE || inner.error == null) &&
            (outer.type == Wire.EVENT || !inner.reqId.isNullOrEmpty()) &&
            (outer.type != Wire.RESPONSE || expectedReqId != null && inner.reqId == expectedReqId) &&
            outer.sessionId.orEmpty() == sessionBucket(inner.sessionId))
        inner
    }

    fun sealBlob(plain: ByteArray, dir: String, nonce: ByteArray = newNonce()): ByteArray {
        require(plain.size <= Wire.MAX_ATTACHMENT_BYTES) { ATTACHMENT_SIZE_ERROR }
        return BLOB_HEADER + nonce + cipher(Cipher.ENCRYPT_MODE, nonce, blobAad(dir)).doFinal(plain)
    }

    fun openBlob(blob: ByteArray, dir: String): ByteArray = authenticate {
        val start = BLOB_HEADER.size + NONCE_SIZE
        require(blob.size.toLong() in BLOB_OVERHEAD.toLong()..(Wire.MAX_ATTACHMENT_BYTES + BLOB_OVERHEAD) &&
            blob.copyOfRange(0, BLOB_HEADER.size).contentEquals(BLOB_HEADER))
        val nonce = blob.copyOfRange(BLOB_HEADER.size, start)
        cipher(Cipher.DECRYPT_MODE, nonce, blobAad(dir)).doFinal(blob, start, blob.size - start)
    }

    private fun frameAad(outer: Envelope) = "agy-e2ee-frame-v1|$hostId|${outer.type}|${outer.sessionId.orEmpty()}".utf8()
    private fun blobAad(dir: String): ByteArray {
        require(dir == C2H || dir == H2C)
        return "agy-e2ee-blob-v1|$hostId|$dir".utf8()
    }

    private fun cipher(mode: Int, nonce: ByteArray, aad: ByteArray): Cipher {
        require(nonce.size == NONCE_SIZE)
        return Cipher.getInstance("AES/GCM/NoPadding").apply {
            init(mode, aesKey, GCMParameterSpec(128, nonce))
            updateAAD(aad)
        }
    }

    companion object {
        const val C2H = "c2h"
        const val H2C = "h2c"
        const val BLOB_OVERHEAD = 33
        const val ENCRYPTED_NAME = "encrypted.bin"
        const val ENCRYPTED_MIME = "application/octet-stream"
        const val PAIR_AGAIN = "主机已升级端到端加密，请重新扫码配对"
        private const val NONCE_SIZE = 12
        private val BLOB_HEADER = byteArrayOf(65, 71, 89, 69, 1)
        private val random = SecureRandom()
        private val encoder = Base64.getUrlEncoder().withoutPadding()
        private val decoder = Base64.getUrlDecoder()

        fun validateKey(key: String) { decodeKey(key) }
        fun blobDigest(blob: ByteArray): String = encode(sha256(blob))

        private fun decodeKey(key: String): ByteArray {
            val decoded = runCatching { decode(key) }.getOrNull()
            require(decoded?.size == 32 && encode(decoded) == key) { "端到端加密密钥须为 43 位 Base64URL" }
            return decoded
        }

        private fun newNonce() = ByteArray(NONCE_SIZE).also(random::nextBytes)
        private fun sha256(bytes: ByteArray) = MessageDigest.getInstance("SHA-256").digest(bytes)
        private fun encode(bytes: ByteArray) = encoder.encodeToString(bytes)
        private fun decode(value: String) = decoder.decode(value)
        private fun String.utf8() = toByteArray(Charsets.UTF_8)
        private fun direction(type: String) = when (type) {
            Wire.REQUEST -> C2H
            Wire.RESPONSE, Wire.EVENT -> H2C
            else -> throw IllegalArgumentException("无效的加密消息类型")
        }

        private inline fun <T> authenticate(block: () -> T): T = try {
            block()
        } catch (e: GeneralSecurityException) {
            throw IOException("端到端加密验证失败", e)
        } catch (e: IllegalArgumentException) {
            throw IOException("端到端加密消息格式无效", e)
        }
    }
}
