package com.androidagy.app.data

import com.androidagy.app.data.files.DownloadTask
import com.androidagy.app.data.files.DownloadTaskStatus
import com.androidagy.app.data.files.FileDownloadManager
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.ProtocolJson
import java.io.File
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.encodeToString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

@OptIn(ExperimentalCoroutinesApi::class)
class FileDownloadManagerTest {
    @get:Rule val folder = TemporaryFolder()

    @Test fun startsAndPersistsCompletedDownload() = runTest {
        val manager = FileDownloadManager(folder.root, backgroundScope)
        val id = manager.startDownload("pc", "session", "docs/report.part", { path ->
            assertEquals("docs/report.part", path)
            attachment
        }) { _, file, progress ->
            file.writeText("data")
            progress(4, 4)
        }
        assertEquals(DownloadTaskStatus.STAGING, manager.tasks.value.single().status)
        runCurrent()
        manager.markSavedToSystemDownloads(id)
        runCurrent()

        val task = manager.tasks.value.single()
        val file = File(requireNotNull(task.localPath))
        assertEquals(DownloadTaskStatus.COMPLETED, task.status)
        assertEquals(File(folder.root, "downloads"), file.parentFile)
        assertEquals("data", file.readText())
        assertEquals(4L, task.downloadedBytes)
        assertTrue(task.savedToSystemDownloads)

        val reloaded = FileDownloadManager(folder.root, backgroundScope)
        runCurrent()
        assertEquals(listOf(task), reloaded.tasks.value)
        assertTrue(file.isFile)
    }

    @Test fun cancelsMidDownloadAndCanRetryTheSameTask() = runTest {
        val manager = FileDownloadManager(folder.root, backgroundScope)
        var partial: File? = null
        val id = manager.startDownload("pc", "session", "docs/report.part", { attachment }) { _, file, progress ->
            partial = file
            file.outputStream().use {
                it.write(byteArrayOf(1, 2))
                progress(2, 4)
                awaitCancellation()
            }
        }
        runCurrent()
        val stagingFile = requireNotNull(partial)
        assertEquals(DownloadTaskStatus.DOWNLOADING, manager.tasks.value.single().status)
        assertTrue(stagingFile.isFile)
        manager.cancel(id)
        runCurrent()
        assertEquals(DownloadTaskStatus.CANCELED, manager.tasks.value.single().status)
        assertFalse(stagingFile.exists())

        manager.retry(id, { attachment }) { _, file, _ -> file.writeText("data") }
        assertEquals(DownloadTaskStatus.STAGING, manager.tasks.value.single().status)
        runCurrent()
        val task = manager.tasks.value.single()
        assertEquals(id, task.id)
        assertEquals(DownloadTaskStatus.COMPLETED, task.status)
        assertEquals("data", File(requireNotNull(task.localPath)).readText())
    }

    @Test fun restoresInterruptedTaskAsCanceledAndCleansPartial() = runTest {
        val id = "c7a37ea1-6b96-4a7b-9d83-3e8bd270ed89"
        val interrupted = DownloadTask(
            id, "pc", "session", "report.part", "report.part", status = DownloadTaskStatus.DOWNLOADING,
            createdAt = 10, updatedAt = 20,
        )
        File(folder.root, "downloads-index.json").writeText(ProtocolJson.encodeToString(listOf(interrupted)))
        val partial = File(folder.newFolder("downloads"), "$id.part").apply { writeText("partial") }

        val manager = FileDownloadManager(folder.root, backgroundScope)
        runCurrent()
        val task = manager.tasks.value.single()
        assertEquals(DownloadTaskStatus.CANCELED, task.status)
        assertEquals("下载中断", task.error)
        assertFalse(partial.exists())
    }

    @Test fun removesTaskAndFileFromDiskAndHistory() = runTest {
        val manager = FileDownloadManager(folder.root, backgroundScope)
        val id = manager.startDownload("pc", "session", "docs/report.part", { attachment }) { _, file, _ ->
            file.writeText("data")
        }
        runCurrent()
        val file = File(requireNotNull(manager.tasks.value.single().localPath))
        assertTrue(file.exists())
        manager.remove(id)
        runCurrent()
        assertTrue(manager.tasks.value.isEmpty())
        assertFalse(file.exists())

        val reloaded = FileDownloadManager(folder.root, backgroundScope)
        runCurrent()
        assertTrue(reloaded.tasks.value.isEmpty())
    }

    private val attachment = AttachmentRef("remote", "report.part", "text/plain", 4, "file")
}
