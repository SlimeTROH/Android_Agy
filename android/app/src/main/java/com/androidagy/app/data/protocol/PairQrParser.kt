package com.androidagy.app.data.protocol

import com.androidagy.app.data.network.RelayAddresses
import com.androidagy.app.data.network.E2EECrypto
import java.net.URI
import java.net.URLDecoder
import java.time.Instant
import kotlinx.serialization.decodeFromString

object PairQrParser {
    fun parse(raw: String): PairQrPayload {
        val value = raw.trim()
        require(value.length in 1..8192) { "二维码内容长度无效" }
        val payload = if (value.startsWith('{')) ProtocolJson.decodeFromString<PairQrPayload>(value) else fromUri(value)
        require(payload.v == Wire.VERSION) { "不支持的配对协议版本" }
        require(payload.pairToken.isNotBlank() && payload.hostId.isNotBlank()) { "二维码缺少主机或配对 Token" }
        require(runCatching { Instant.parse(payload.expiresAt) }.isSuccess) { "二维码有效期格式无效" }
        payload.tlsPin?.let { RelayAddresses.origin(payload.relayUrl, it) }
        payload.e2eeKey?.let(E2EECrypto::validateKey)
        return payload
    }

    private fun fromUri(value: String): PairQrPayload {
        val uri = runCatching { URI(value) }.getOrElse { throw IllegalArgumentException("请扫描 AndroidAgy 配对二维码") }
        require(uri.scheme == "agy-pair" && uri.host == "v1" && uri.rawUserInfo == null &&
            uri.port == -1 && uri.rawPath.isNullOrEmpty() && uri.rawFragment == null
        ) { "请扫描 AndroidAgy 配对二维码" }
        val params = mutableMapOf<String, String>()
        for (part in uri.rawQuery.orEmpty().split('&')) {
            val delimiter = part.indexOf('=')
            if (delimiter < 0) continue
            val key = URLDecoder.decode(part.substring(0, delimiter), Charsets.UTF_8.name())
            val field = URLDecoder.decode(part.substring(delimiter + 1), Charsets.UTF_8.name())
            require(params.put(key, field) == null) { "二维码参数重复" }
        }
        fun required(name: String): String = params[name]?.takeIf(String::isNotBlank)
            ?: throw IllegalArgumentException("二维码缺少 $name")
        return PairQrPayload(
            v = Wire.VERSION,
            relayUrl = required("relayUrl"),
            pairToken = required("pairToken"),
            hostId = required("hostId"),
            expiresAt = required("expiresAt"),
            hostName = params["hostName"],
            tlsPin = params["tlsPin"],
            e2eeKey = params["e2eeKey"],
        )
    }
}
