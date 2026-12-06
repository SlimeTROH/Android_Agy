package com.androidagy.app.data.network

import java.io.IOException
import java.security.MessageDigest
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import java.util.Base64
import java.util.Locale
import javax.net.ssl.SSLContext
import javax.net.ssl.X509TrustManager
import okhttp3.ConnectionSpec
import okhttp3.HttpUrl
import okhttp3.OkHttpClient

object TlsPinning {
    fun validate(pin: String) {
        decode(pin)
    }

    internal fun transport(base: OkHttpClient, origin: HttpUrl, pin: String): OkHttpClient {
        require(origin.isHttps) { "TLS 证书指纹需要 HTTPS / WSS" }
        val expected = decode(pin)
        val host = origin.host
        val trust = object : X509TrustManager {
            override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String) {
                throw CertificateException("Pinned Relay does not authenticate client certificates")
            }

            override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String) {
                verify(chain.firstOrNull(), host, expected)
            }

            override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
        }
        val ssl = SSLContext.getInstance("TLS").apply { init(null, arrayOf(trust), null) }
        return base.newBuilder()
            .sslSocketFactory(ssl.socketFactory, trust)
            .connectionSpecs(listOf(ConnectionSpec.MODERN_TLS))
            .hostnameVerifier { requestedHost, session ->
                requestedHost.equals(host, ignoreCase = true) && runCatching {
                    verify(session.peerCertificates.firstOrNull() as? X509Certificate, host, expected)
                }.isSuccess
            }
            .followRedirects(false)
            .followSslRedirects(false)
            .addInterceptor { chain ->
                if (!matchesOrigin(origin, chain.request().url)) {
                    throw IOException("Relay TLS connection must stay on its pinned origin")
                }
                chain.proceed(chain.request())
            }
            .build()
    }

    internal fun matchesOrigin(origin: HttpUrl, target: HttpUrl): Boolean =
        origin.isHttps && target.isHttps && origin.host == target.host && origin.port == target.port

    private fun decode(pin: String): ByteArray {
        require(pin.startsWith(PREFIX) && pin.length == PREFIX.length + 44) { "TLS 证书指纹格式须为 sha256/<Base64>" }
        val base64 = pin.substring(PREFIX.length)
        val digest = runCatching { Base64.getDecoder().decode(base64) }.getOrNull()
        require(digest != null && digest.size == 32 && Base64.getEncoder().encodeToString(digest) == base64) {
            "TLS 证书指纹须为 32 字节 SHA-256 的标准 Base64"
        }
        return digest
    }

    private fun verify(leaf: X509Certificate?, host: String, expected: ByteArray) {
        if (leaf == null) throw CertificateException("Relay provided no leaf certificate")
        leaf.checkValidity()
        if (!matchesSan(leaf, host)) throw CertificateException("Relay certificate SAN does not match $host")
        val actual = MessageDigest.getInstance("SHA-256").digest(leaf.publicKey.encoded)
        if (!MessageDigest.isEqual(actual, expected)) throw CertificateException("Relay TLS pin mismatch")
    }

    private fun matchesSan(leaf: X509Certificate, host: String): Boolean {
        val ip = ':' in host || host.isIpv4Literal()
        val sanType = if (ip) 7 else 2
        return leaf.subjectAlternativeNames.orEmpty().any { entry ->
            val value = entry.getOrNull(1) as? String
            entry.firstOrNull() == sanType && value != null && if (ip) {
                // Canonicalize IP literals without performing a DNS lookup.
                runCatching { HttpUrl.Builder().scheme("https").host(value).build().host }.getOrNull() == host
            } else {
                matchesDns(host, value)
            }
        }
    }

    private fun matchesDns(host: String, san: String): Boolean {
        val normalizedHost = host.lowercase(Locale.ROOT).removeSuffix(".")
        val normalizedSan = san.lowercase(Locale.ROOT).removeSuffix(".")
        if ('*' !in normalizedSan) return normalizedHost == normalizedSan
        if (!normalizedSan.startsWith("*.") || '*' in normalizedSan.substring(2)) return false
        val suffix = normalizedSan.substring(1)
        return normalizedHost.endsWith(suffix) && normalizedHost.length > suffix.length &&
            '.' !in normalizedHost.dropLast(suffix.length)
    }

    private const val PREFIX = "sha256/"
}
