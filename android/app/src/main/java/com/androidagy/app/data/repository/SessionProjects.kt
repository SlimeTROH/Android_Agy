package com.androidagy.app.data.repository

import com.androidagy.app.data.protocol.ProjectInfo
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.Wire
import java.util.Locale

data class ProjectKey(val engine: String, val id: String)

data class ProjectGroup(val key: String, val projects: List<ProjectInfo>, val sessions: List<SessionSummary>) {
    val project: ProjectInfo? get() = projects.firstOrNull()
    val workspacePath: String? get() = projects.firstNotNullOfOrNull { it.path?.takeIf(String::isNotBlank) }
    val projectIdForCreate: String? get() = projects.firstOrNull { it.engine == Wire.DESKTOP }?.id
}

object SessionProjects {
    const val UNGROUPED_KEY = "ungrouped"

    fun projectKey(session: SessionSummary): ProjectKey? {
        val id = session.projectId?.takeIf(String::isNotBlank)
            ?: session.cwd?.takeIf { session.engine == Wire.ACP && it.isNotBlank() }?.let(::workspaceId)
        return id?.let { ProjectKey(session.engine, it) }
    }

    fun catalog(projects: List<ProjectInfo>, sessions: List<SessionSummary>): List<ProjectInfo> {
        val entries = projects.associateBy { ProjectKey(it.engine, it.id) }.toMutableMap()
        val grouped = sessions.groupBy(::projectKey)
        for ((key, members) in grouped) {
            if (key == null) continue
            val existing = entries[key]
            val path = existing?.path?.takeIf(String::isNotBlank)
                ?: members.firstNotNullOfOrNull { it.projectPath?.takeIf(String::isNotBlank) }
                ?: members.firstNotNullOfOrNull { it.cwd?.takeIf(String::isNotBlank) }
            val name = existing?.name?.takeIf { it.isNotBlank() && it != key.id }
                ?: members.firstNotNullOfOrNull { it.projectName?.takeIf(String::isNotBlank) }
                ?: path?.trimEnd('/', '\\')?.substringAfterLast('/')?.substringAfterLast('\\')?.takeIf(String::isNotBlank)
                ?: key.id
            entries[key] = ProjectInfo(key.id, name, path, key.engine, maxOf(existing?.sessionCount ?: 0, members.size))
        }
        return entries.values.sortedWith(compareBy({ it.name.lowercase(Locale.ROOT) }, { it.engine }, { it.id }))
    }

    fun groups(projects: List<ProjectInfo>, sessions: List<SessionSummary>): List<ProjectGroup> {
        val catalog = catalog(projects, sessions)
        val groupKeyByProject = catalog.associate { project ->
            ProjectKey(project.engine, project.id) to groupKey(project)
        }
        val membersByGroup = sessions.groupBy { groupKeyByProject[projectKey(it)] }
        val groups = catalog.groupBy(::groupKey).map { (key, projects) ->
            val representativeFirst = projects.sortedByDescending(ProjectInfo::sessionCount)
            ProjectGroup(key, representativeFirst, membersByGroup[key].orEmpty())
        }.sortedWith(compareByDescending<ProjectGroup> { it.sessions.size }
            .thenBy { it.project?.name.orEmpty().lowercase(Locale.ROOT) }
            .thenBy { it.key })
        val ungrouped = membersByGroup[null] ?: return groups
        val (active, empty) = groups.partition { it.sessions.isNotEmpty() }
        return active + ProjectGroup(UNGROUPED_KEY, emptyList(), ungrouped) + empty
    }

    private fun groupKey(project: ProjectInfo): String {
        val path = project.path?.takeIf(String::isNotBlank)
        return if (path != null) "path:${workspaceId(path)}" else "project:${project.engine}:${project.id}"
    }

    fun filter(sessions: List<SessionSummary>, project: ProjectKey?, ungrouped: Boolean = false): List<SessionSummary> = when {
        ungrouped -> sessions.filter { projectKey(it) == null }
        project != null -> sessions.filter { projectKey(it) == project }
        else -> sessions
    }

    private fun workspaceId(raw: String): String {
        val path = raw.trim().replace('\\', '/')
        val windows = '\\' in raw || path.startsWith("//") || (path.length >= 2 && path[1] == ':')
        val segments = path.split('/').filter(String::isNotEmpty)
        val volume = when {
            windows && path.startsWith("//") -> "//" + segments.take(2).joinToString("/")
            windows && path.length >= 2 && path[1] == ':' -> path.take(2)
            else -> ""
        }
        val remainder = path.drop(volume.length)
        val rooted = remainder.startsWith('/') || volume.startsWith("//")
        val cleaned = ArrayDeque<String>()
        for (part in remainder.split('/')) {
            when (part) {
                "", "." -> Unit
                ".." -> {
                    if (cleaned.isNotEmpty() && cleaned.last() != "..") cleaned.removeLast()
                    else if (!rooted) cleaned.addLast(part)
                }
                else -> cleaned.addLast(part)
            }
        }
        val base = if (rooted && (!volume.startsWith("//") || cleaned.isNotEmpty())) "$volume/" else volume
        val result = (base + cleaned.joinToString("/")).ifEmpty { "." }
        return if (windows) result.replace('/', '\\').lowercase(Locale.ROOT) else result
    }
}
