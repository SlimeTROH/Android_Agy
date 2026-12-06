package com.androidagy.app.data.repository

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.AtomicFile
import com.androidagy.app.data.protocol.ProtocolJson
import java.io.File
import java.io.FileNotFoundException
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString

@Serializable
data class HostProfile(
    val hostId: String,
    val name: String,
    val relayUrl: String,
    val wsUrl: String,
    val deviceId: String,
    val expiresAt: String,
    val token: String,
    val tlsPin: String? = null,
    val e2eeKey: String? = null,
) {
    val tlsPinned: Boolean get() = tlsPin != null
    val e2eeEnabled: Boolean get() = e2eeKey != null

    override fun toString(): String = "HostProfile(hostId=$hostId, name=$name, relayUrl=$relayUrl)"
}

@Serializable
internal data class StoredHosts(val hosts: List<HostProfile> = emptyList(), val activeHostId: String? = null)

internal class SecureHostStore(context: Context) {
    private val file = AtomicFile(File(context.noBackupFilesDir, "host-profiles.aes"))
    private val associatedData = "${context.packageName}:host-profiles:v1".toByteArray(Charsets.UTF_8)

    fun load(): StoredHosts {
        val encrypted = try {
            file.readFully()
        } catch (_: FileNotFoundException) {
            return StoredHosts()
        }
        require(encrypted.size >= 1 + IV_BYTES + TAG_BITS / 8 && encrypted[0] == FORMAT_VERSION) {
            "设备凭证存储格式无效"
        }
        val cipher = Cipher.getInstance(TRANSFORMATION)
        val iv = encrypted.copyOfRange(1, 1 + IV_BYTES)
        cipher.init(Cipher.DECRYPT_MODE, key(create = false), GCMParameterSpec(TAG_BITS, iv))
        cipher.updateAAD(associatedData)
        val plain = cipher.doFinal(encrypted, 1 + IV_BYTES, encrypted.size - 1 - IV_BYTES)
        return try {
            ProtocolJson.decodeFromString(plain.toString(Charsets.UTF_8))
        } finally {
            plain.fill(0)
        }
    }

    fun save(hosts: StoredHosts) {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, key(create = true))
        cipher.updateAAD(associatedData)
        val plain = ProtocolJson.encodeToString(hosts).toByteArray(Charsets.UTF_8)
        val ciphertext = try {
            cipher.doFinal(plain)
        } finally {
            plain.fill(0)
        }
        check(cipher.iv.size == IV_BYTES) { "Android Keystore GCM IV 长度异常" }
        val stream = file.startWrite()
        try {
            stream.write(FORMAT_VERSION.toInt())
            stream.write(cipher.iv)
            stream.write(ciphertext)
            file.finishWrite(stream)
        } catch (error: Throwable) {
            file.failWrite(stream)
            throw error
        }
    }

    private fun key(create: Boolean): SecretKey {
        val keystore = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        val existing = keystore.getKey(KEY_ALIAS, null) as? SecretKey
        if (existing != null) return existing
        check(create) { "Android Keystore 中的设备凭证密钥不可用" }
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore").apply {
            init(KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setRandomizedEncryptionRequired(true)
                .build())
        }.generateKey()
    }

    private companion object {
        const val KEY_ALIAS = "androidagy.host-profiles.v1"
        const val TRANSFORMATION = "AES/GCM/NoPadding"
        const val FORMAT_VERSION: Byte = 1
        const val IV_BYTES = 12
        const val TAG_BITS = 128
    }
}
