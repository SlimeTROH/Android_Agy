package com.androidagy.app.data

import com.androidagy.app.data.network.RelayApiClient
import com.androidagy.app.data.network.RelaySocketManager
import com.androidagy.app.data.network.SocketState
import com.androidagy.app.data.network.SocketUpdate
import com.androidagy.app.data.network.UploadSource
import com.androidagy.app.data.network.newRelayTransport
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.CommandsList
import com.androidagy.app.data.protocol.CommandsListRequest
import com.androidagy.app.data.protocol.FilesDownloadRequest
import com.androidagy.app.data.protocol.FilesListRequest
import com.androidagy.app.data.protocol.FilesListResponse
import com.androidagy.app.data.protocol.HostStatus
import com.androidagy.app.data.protocol.ModelList
import com.androidagy.app.data.protocol.PairClaimRequest
import com.androidagy.app.data.protocol.PairCreateRequest
import com.androidagy.app.data.protocol.PairCreateResponse
import com.androidagy.app.data.protocol.ProjectList
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.SessionCreate
import com.androidagy.app.data.protocol.SessionDetail
import com.androidagy.app.data.protocol.SessionSend
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.SessionUpdate
import com.androidagy.app.data.protocol.SessionsList
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import java.io.File
import java.net.Proxy
import java.net.ServerSocket
import java.nio.file.Files
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.filterIsInstance
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.mapNotNull
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Test

class RelayLiveTest {
    @Test
    fun androidClientsPairAndCallRealBridge() = runBlocking {
        val configured = System.getenv("ANDROIDAGY_LIVE_BRIDGE")
        assumeTrue("Set ANDROIDAGY_LIVE_BRIDGE to exercise a real Windows bridge", !configured.isNullOrBlank())
        val binary = File(requireNotNull(configured)).absoluteFile
        check(binary.isFile) { "ANDROIDAGY_LIVE_BRIDGE does not reference a built executable" }
        val workspace = System.getenv("ANDROIDAGY_WORKSPACE")?.let(::File)
            ?: requireNotNull(binary.parentFile?.parentFile) { "Could not resolve the bridge workspace" }
        val scratch = File(workspace, ".work/live-android-tests").apply { mkdirs() }
        val run = Files.createTempDirectory(scratch.toPath(), "bridge-").toFile()
        val isolatedWorkspace = File(run, "workspace").apply { check(mkdir()) }
        val command = File(isolatedWorkspace, ".gemini/skills/android-jvm-fixture/SKILL.md")
        check(command.parentFile?.mkdirs() == true)
        command.writeText("---\nname: android-jvm-fixture\ndescription: Android live test command\n---\n")
        val realCli = System.getenv("ANDROIDAGY_LIVE_AGY") ?: File(System.getenv("LOCALAPPDATA"), "agy/bin/agy.exe").path
        check(File(realCli).isFile) { "Set ANDROIDAGY_LIVE_AGY to the installed agy executable" }
        val port = freePort()
        val pairPort = freePort()
        val origin = "http://127.0.0.1:$port"
        val state = File(run, "state")
        val process = ProcessBuilder(binary.path, "--mode", "direct", "--listen", "127.0.0.1:$port",
            "--public-url", origin, "--pair-port", pairPort.toString(), "--state-dir", state.path,
            "--workspace", isolatedWorkspace.path, "--agy", realCli, "--agy-home", File(run, "agy-home").path)
            .directory(isolatedWorkspace)
            .redirectErrorStream(true)
            .redirectOutput(File(run, "bridge.log"))
            .start()
        val transport = newRelayTransport().newBuilder().proxy(Proxy.NO_PROXY).build()
        try {
            val api = RelayApiClient(transport)
            withTimeout(25_000L) {
                while (true) {
                    check(process.isAlive) { "Bridge exited during startup (${process.exitValue()})" }
                    val ready = runCatching {
                        val request = Request.Builder().url("http://127.0.0.1:$pairPort/pair/status").build()
                        withContext(Dispatchers.IO) {
                            transport.newCall(request).execute().use {
                                val data = ProtocolJson.parseToJsonElement(it.body!!.string()).jsonObject
                                data["online"]?.jsonPrimitive?.booleanOrNull == true && data["pairCode"] != null
                            }
                        }
                    }.getOrDefault(false)
                    if (ready) break
                    delay(150)
                }
            }
            assertEquals("ok", api.health(origin).status)
            val identity = ProtocolJson.decodeFromString<Identity>(File(state, "host.json").readText())
            val request = Request.Builder().url("$origin/api/v1/pair/create")
                .header("Authorization", "Bearer ${identity.secret}")
                .header("X-AGY-Host-ID", identity.id)
                .post(ProtocolJson.encodeToString(PairCreateRequest(identity.id)).toRequestBody("application/json".toMediaType()))
                .build()
            val pair = withContext(Dispatchers.IO) {
                transport.newCall(request).execute().use {
                    assertEquals(200, it.code)
                    ProtocolJson.decodeFromString<PairCreateResponse>(requireNotNull(it.body).string())
                }
            }
            val claim = api.claim(origin, PairClaimRequest(pairToken = pair.pairToken, deviceName = "Android integration JVM"))
            assertEquals(identity.id, claim.hostId)
            assertTrue(api.hosts(origin, claim.deviceToken).single().online)
            RelaySocketManager(claim.hostId, claim.wsUrl, claim.deviceToken, this, transport).use { manager ->
                manager.setEnabled(true)
                withTimeout(15_000L) { manager.status.first { it.state == SocketState.CONNECTED } }
                val host = manager.request<HostStatus>(Wire.HOST_STATUS)
                assertTrue(host.host.online)
                assertEquals("direct", host.host.mode)
                assertTrue(host.engines.any { it.engine == Wire.ACP && it.available })
                assertTrue(host.engines.any { it.engine == Wire.DESKTOP && it.available })
                val models = manager.request<ModelList>(Wire.MODELS_LIST).models
                assertTrue("Expected the real agy model catalog", models.isNotEmpty())
                val sessions = manager.request<SessionsList>(Wire.SESSIONS_LIST).sessions
                assertEquals("Unified listing must contain unique session IDs", sessions.size, sessions.map { it.id }.distinct().size)
                val desktopCount = sessions.count { it.engine == Wire.DESKTOP }
                assertTrue("Expected real Desktop conversations in sessions.list", desktopCount > 0)
                val projects = manager.request<ProjectList>(Wire.PROJECTS_LIST).projects
                assertTrue("Configured ACP workspace must appear in projects.list", projects.any {
                    it.engine == Wire.ACP && it.path?.let { path -> File(path).canonicalFile == isolatedWorkspace.canonicalFile } == true
                })
                val listed = projects.map { it.engine to it.id }.toSet()
                assertTrue("Referenced Desktop projects must appear in projects.list", sessions.filter { it.engine == Wire.DESKTOP }
                    .mapNotNull { it.projectId?.let { id -> Wire.DESKTOP to id } }.all { it in listed })

                val session = manager.request<SessionSummary>(Wire.SESSIONS_CREATE, data = ProtocolJson.encodeToJsonElement(
                    SessionCreate(engine = Wire.ACP, cwd = isolatedWorkspace.path, title = "Android attachment test"),
                ))
                manager.trackSession(session.id)
                val config = verifyConfiguration(manager, session)
                val commands = manager.request<CommandsList>(Wire.COMMANDS_LIST, session.id,
                    ProtocolJson.encodeToJsonElement(CommandsListRequest())).commands
                assertTrue("Bridge advertised the built-in command list", commands.any { it.name == "/plan" && it.category == "builtin" })
                assertTrue("Bridge discovered the session workspace skill", commands.any {
                    it.name == "/android-jvm-fixture" && it.category == "skill"
                })
                val downloadedBytes = verifyFileDownload(manager, api, session.id, isolatedWorkspace, run, origin, claim.deviceToken)
                val payload = "AndroidAgy JVM fixture\r\n排查日志\r\n".toByteArray()
                val sent = AtomicLong()
                val uploaded = api.uploadAttachment(origin, claim.deviceToken,
                    UploadSource("安卓日志.txt", "text/plain", payload.size.toLong()) { payload.inputStream() },
                ) { bytes, _ -> sent.set(bytes) }
                assertEquals(payload.size.toLong(), uploaded.size)
                assertEquals(payload.size.toLong(), sent.get())
                assertEquals("安卓日志.txt", uploaded.name)
                assertEquals("file", uploaded.kind)

                val userMessage = async(start = CoroutineStart.UNDISPATCHED) {
                    withTimeout(30_000L) {
                        manager.events.filterIsInstance<SocketUpdate.Message>().mapNotNull { update ->
                            val envelope = update.envelope
                            if (envelope.method != Wire.TIMELINE_EVENT || envelope.sessionId != session.id) null
                            else envelope.data?.let { ProtocolJson.decodeFromJsonElement<TimelineEvent>(it) }
                        }.first { it.type == Wire.USER_MESSAGE && it.attachments.any { file -> file.id == uploaded.id } }
                    }
                }
                manager.requestData(Wire.SESSIONS_SEND, session.id,
                    ProtocolJson.encodeToJsonElement(SessionSend("", listOf(uploaded))))
                val attachment = userMessage.await().attachments.single()
                val saved = File(requireNotNull(attachment.localPath) { "Bridge did not publish the saved attachment path" }).canonicalFile
                val uploadDirectory = File(isolatedWorkspace, ".androidagy-uploads").canonicalFile
                assertTrue("Bridge wrote the file outside its intended staging directory", saved.toPath().startsWith(uploadDirectory.toPath()))
                assertArrayEquals(payload, saved.readBytes())
                val history = manager.request<SessionDetail>(Wire.SESSIONS_GET, session.id).history
                assertTrue("User attachment must survive session history", history.any { attachment in it.attachments })
                manager.requestData(Wire.SESSIONS_CANCEL, session.id)
                println("Live bridge: pair/create=200, pair/claim=200, host.status=online/direct, " +
                    "models.list=${models.size}, sessions.list=${sessions.size} (Desktop=$desktopCount), " +
                    "projects.list=${projects.size}, sessions.update=${config.model}/${config.effort}, " +
                    "commands.list=${commands.size}, files.download=$downloadedBytes bytes across two reads, " +
                    "attachments.upload=${payload.size} bytes, sessions.send=attachment-only")
            }
        } finally {
            transport.dispatcher.cancelAll()
            transport.connectionPool.evictAll()
            transport.dispatcher.executorService.shutdown()
            process.destroy()
            if (!process.waitFor(3, TimeUnit.SECONDS)) process.destroyForcibly().waitFor(3, TimeUnit.SECONDS)
        }
        Unit
    }

    private suspend fun verifyFileDownload(
        manager: RelaySocketManager,
        api: RelayApiClient,
        sessionId: String,
        workspace: File,
        run: File,
        origin: String,
        token: String,
    ): Int {
        val folder = File(workspace, "reports").apply { check(mkdir()) }
        val name = "工作区报告.txt"
        val content = "AndroidAgy reverse attachment fixture\r\n工作区报告\r\n".toByteArray()
        File(folder, name).writeBytes(content)
        val list = manager.request<FilesListResponse>(Wire.FILES_LIST, sessionId,
            ProtocolJson.encodeToJsonElement(FilesListRequest()))
        val directory = list.entries.single { it.name == folder.name && it.isDir }
        val children = manager.request<FilesListResponse>(Wire.FILES_LIST, sessionId,
            ProtocolJson.encodeToJsonElement(FilesListRequest(directory.path)))
        val entry = children.entries.single { it.name == name && !it.isDir }
        assertEquals(content.size.toLong(), entry.size)
        val staged = manager.request<AttachmentRef>(Wire.FILES_DOWNLOAD, sessionId,
            ProtocolJson.encodeToJsonElement(FilesDownloadRequest(entry.path)))
        assertEquals(name, staged.name)
        assertEquals(content.size.toLong(), staged.size)
        for (read in 1..2) {
            val destination = File(run, "download-$read.txt")
            val progress = AtomicLong()
            api.downloadClientAttachment(origin, token, staged.id, destination) { received, _ -> progress.set(received) }
            assertArrayEquals(content, destination.readBytes())
            assertEquals(content.size.toLong(), progress.get())
        }
        return content.size
    }

    private suspend fun verifyConfiguration(manager: RelaySocketManager, initial: SessionSummary): SessionSummary {
        val startingModel = requireNotNull(initial.model)
        val startingEffort = requireNotNull(initial.effort)
        val effortNames = requireNotNull(initial.availableEfforts) + listOf("low", "medium", "high", "xhigh", "max")
        fun nativeModel(id: String): String = if (id.substringAfterLast('-') in effortNames) id.substringBeforeLast('-') else id
        suspend fun update(body: SessionUpdate) = manager.request<SessionSummary>(Wire.SESSIONS_UPDATE, initial.id,
            ProtocolJson.encodeToJsonElement(body))

        val advertised = requireNotNull(initial.availableModels)
        val alternate = advertised.first {
            it.id.startsWith("gemini-") && nativeModel(it.id) != nativeModel(startingModel)
        }
        val changed = update(SessionUpdate(model = alternate.id))
        assertEquals(nativeModel(alternate.id), nativeModel(requireNotNull(changed.model)))
        val effort = requireNotNull(changed.availableEfforts).first { it != changed.effort }
        val configured = update(SessionUpdate(effort = effort))
        assertEquals(effort, configured.effort)
        assertEquals(nativeModel(alternate.id), nativeModel(requireNotNull(configured.model)))

        val refreshed = manager.request<SessionDetail>(Wire.SESSIONS_GET, initial.id).session
        assertEquals(configured.model, refreshed.model)
        assertEquals(configured.effort, refreshed.effort)

        val restored = update(SessionUpdate(model = startingModel, effort = startingEffort))
        assertEquals(startingModel, restored.model)
        assertEquals(startingEffort, restored.effort)
        return configured
    }

    private fun freePort(): Int = ServerSocket(0).use { it.localPort }

    @Serializable
    private class Identity(val id: String, val secret: String)
}
