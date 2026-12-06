package com.androidagy.app.data

import com.androidagy.app.data.protocol.ProjectInfo
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.ProjectKey
import com.androidagy.app.data.repository.SessionProjects
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class SessionProjectsTest {
    @Test
    fun groupsKnownAndSessionOnlyProjectsAndKeepsUngroupedSessions() {
        val cwd = "D:\\Work\\Demo"
        val pinned = ProjectInfo("d:\\work\\demo", "Demo 项目", cwd, Wire.ACP)
        val desktop = SessionSummary("d1", Wire.DESKTOP, Wire.IDLE,
            projectId = "desktop-42", projectName = "设计工作台", cwd = "D:\\Design")
        val oldAcp = SessionSummary("a1", Wire.ACP, Wire.IDLE, cwd = "D:/Work/scratch/../Demo/")
        val newAcp = SessionSummary("a2", Wire.ACP, Wire.RUNNING, projectId = pinned.id, projectName = "Demo 项目")
        val loose = SessionSummary("d2", Wire.DESKTOP, Wire.IDLE, cwd = "D:\\Orphan")
        val sessions = listOf(oldAcp, desktop, newAcp, loose)

        val catalog = SessionProjects.catalog(listOf(pinned), sessions)
        assertEquals(listOf(pinned.copy(sessionCount = 2),
            ProjectInfo("desktop-42", "设计工作台", "D:\\Design", Wire.DESKTOP, 1)), catalog)
        val groups = SessionProjects.groups(catalog, sessions)
        assertEquals(listOf(oldAcp, newAcp), groups[0].sessions)
        assertEquals(listOf(desktop), groups[1].sessions)
        assertNull(groups[2].project)
        assertEquals(listOf(loose), groups[2].sessions)

        val unused = ProjectInfo("d:\\empty", "Empty", "D:\\Empty", Wire.ACP)
        val lastGroup = SessionProjects.groups(catalog + unused, sessions).last()
        assertEquals(unused, lastGroup.project)
        assertEquals(emptyList<SessionSummary>(), lastGroup.sessions)
    }

    @Test
    fun mergesWindowsWorkspaceAcrossEnginesAndPreservesBothNewTaskPresets() {
        val acpCwd = "c:\\workspaces\\ExampleRepo"
        val acp = ProjectInfo("c:\\workspaces\\examplerepo", "ExampleRepo", acpCwd, Wire.ACP)
        val desktop = ProjectInfo("desktop-example", "ExampleRepo", "C:/workspaces/ExampleRepo", Wire.DESKTOP)
        val empty = ProjectInfo("empty", "A Project", "C:/workspaces/AProject", Wire.DESKTOP)
        val acpSession = SessionSummary("acp-session", Wire.ACP, Wire.IDLE, projectId = acp.id)
        val desktopSession = SessionSummary("desktop-session", Wire.DESKTOP, Wire.IDLE, projectId = desktop.id)

        val groups = SessionProjects.groups(listOf(empty, acp, desktop), listOf(acpSession, desktopSession))
        assertEquals(2, groups.size)
        val merged = groups.first()
        assertEquals("ExampleRepo", merged.project?.name)
        assertEquals(listOf(acpSession, desktopSession), merged.sessions)
        assertEquals(desktop.id, merged.projectIdForCreate)
        assertTrue(merged.workspacePath == acpCwd || merged.workspacePath == desktop.path)
        assertEquals(empty, groups.last().project)

        val desktopOnlyActive = SessionProjects.groups(listOf(acp, desktop), listOf(desktopSession)).single()
        assertEquals(merged.key, desktopOnlyActive.key)
        assertEquals(listOf(desktopSession), desktopOnlyActive.sessions)
        assertEquals(desktop.path, desktopOnlyActive.workspacePath)
        assertEquals(desktop.id, desktopOnlyActive.projectIdForCreate)
    }

    @Test
    fun unifiedProjectKeepsNativePathWhenSessionCwdIsNested() {
        val project = ProjectInfo("native-project", "Project", "D:/Project", Wire.DESKTOP)
        val workspace = ProjectInfo("d:\\project", "Project workspace", "d:\\project", Wire.ACP)
        val session = SessionSummary("new-session", Wire.DESKTOP, Wire.IDLE,
            projectId = project.id, projectPath = project.path, cwd = "D:/Project/subdir")
        val group = SessionProjects.groups(listOf(project, workspace), listOf(session)).single()

        assertEquals(project.path, group.workspacePath)
        assertEquals(project.id, group.projectIdForCreate)
        assertEquals(listOf(session), group.sessions)
        assertEquals(project.path, SessionProjects.catalog(emptyList(), listOf(session)).single().path)
    }

    @Test
    fun filtersByEngineAndIdAndNormalizesLegacyWorkspacePaths() {
        val unix = SessionSummary("a1", Wire.ACP, Wire.IDLE, cwd = "/home/agent/../Project/")
        val unc = SessionSummary("a2", Wire.ACP, Wire.IDLE, cwd = "\\\\SERVER\\Team\\Work\\.")
        val desktop = SessionSummary("d1", Wire.DESKTOP, Wire.IDLE, projectId = "/home/Project")
        val loose = SessionSummary("d2", Wire.DESKTOP, Wire.IDLE)
        val sessions = listOf(unix, unc, desktop, loose)

        assertEquals(ProjectKey(Wire.ACP, "/home/Project"), SessionProjects.projectKey(unix))
        assertEquals(ProjectKey(Wire.ACP, "\\\\server\\team\\work"), SessionProjects.projectKey(unc))
        assertEquals(listOf(unix), SessionProjects.filter(sessions, ProjectKey(Wire.ACP, "/home/Project")))
        assertEquals(listOf(desktop), SessionProjects.filter(sessions, ProjectKey(Wire.DESKTOP, "/home/Project")))
        assertEquals(listOf(loose), SessionProjects.filter(sessions, null, ungrouped = true))
        assertEquals(sessions, SessionProjects.filter(sessions, null))
    }
}
