package com.androidagy.app.data.protocol

fun filterCommands(commands: List<CommandInfo>, query: String, category: String? = null): List<CommandInfo> {
    val needle = query.trim()
    return commands.filter { command ->
        (category == null || command.category == category) &&
            (needle.isEmpty() || command.name.contains(needle, ignoreCase = true) ||
                command.description.contains(needle, ignoreCase = true) ||
                command.source.contains(needle, ignoreCase = true) ||
                command.argumentHint?.contains(needle, ignoreCase = true) == true)
    }
}
