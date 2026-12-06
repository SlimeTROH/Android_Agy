package com.androidagy.app.data.repository

data class HostChoice(
    val id: String,
    val name: String,
    val origin: String,
    val tlsPin: String? = null,
    val e2eeEnabled: Boolean = false,
) {
    val tlsPinned: Boolean get() = tlsPin != null
}

fun HostProfile.toHostChoice(): HostChoice = HostChoice(hostId, name, relayUrl, tlsPin, e2eeEnabled)
