package com.androidagy.app.data

import com.androidagy.app.data.protocol.CommandInfo
import com.androidagy.app.data.protocol.CommandsList
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.filterCommands
import kotlinx.serialization.decodeFromString
import org.junit.Assert.assertEquals
import org.junit.Test

class CommandSearchTest {
    private val commands = listOf(
        CommandInfo("/plan", "制定实施计划", "builtin", "Antigravity"),
        CommandInfo("/codex-status", "显示运行状态", "plugin", "Codex"),
        CommandInfo("/report", "保存计划报告", "skill", "Workspace", "<output-path>"),
    )

    @Test
    fun searchesCommandsByNameDescriptionAndSource() {
        assertEquals(commands, filterCommands(commands, " "))
        assertEquals(listOf(commands[1]), filterCommands(commands, " /CODEX "))
        assertEquals(listOf(commands[0], commands[2]), filterCommands(commands, "计划"))
        assertEquals(listOf(commands[2]), filterCommands(commands, "WORKSPACE"))
        assertEquals(listOf(commands[2]), filterCommands(commands, "output-path"))
    }

    @Test
    fun filtersServerCommandsWithinSelectedCategory() {
        val response = ProtocolJson.decodeFromString<CommandsList>(
            """{"commands":[{"name":"/plan","description":"计划","category":"builtin","source":"Antigravity"},
                {"name":"/report","description":"计划报告","category":"skill","source":"Workspace","argumentHint":"<path>"}]}""",
        )
        assertEquals(listOf(response.commands[1]), filterCommands(response.commands, "计划", "skill"))
        assertEquals(emptyList<CommandInfo>(), filterCommands(response.commands, "计划", "plugin"))
    }
}
