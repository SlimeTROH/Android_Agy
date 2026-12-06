package com.androidagy.app.ui.session

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.AskQuestionAnswer
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.repository.approvalDetails
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull

private data class QuestionOption(val id: String, val text: String)

private data class Question(val text: String, val multiSelect: Boolean, val options: List<QuestionOption>)

private fun TimelineEvent.questions(): List<Question> {
    val data = this.data as? JsonObject
    val entries = data?.get("questions") as? JsonArray
    return entries.orEmpty().mapNotNull { entry ->
        val item = entry as? JsonObject ?: return@mapNotNull null
        val text = item.string("question")?.takeIf(String::isNotBlank) ?: return@mapNotNull null
        val multiSelect = (item["isMultiSelect"] as? JsonPrimitive)?.booleanOrNull == true
        val options = (item["options"] as? JsonArray).orEmpty().mapNotNull option@{ option ->
            val choice = option as? JsonObject
            val id = choice.string("id")?.takeIf(String::isNotBlank) ?: return@option null
            QuestionOption(id, choice.string("text")?.takeIf(String::isNotBlank) ?: id)
        }
        Question(text, multiSelect, options)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun AskQuestionSheet(
    event: TimelineEvent,
    conversation: String,
    enabled: Boolean,
    error: String?,
    onDismiss: () -> Unit,
    onSubmit: (List<AskQuestionAnswer>) -> Unit,
    onCancel: () -> Unit,
) {
    val questions = remember(event.data) { event.questions() }
    val selectedOptions = remember(event.permissionId) { mutableStateMapOf<Int, Set<String>>() }
    val writeIns = remember(event.permissionId) { mutableStateMapOf<Int, String>() }
    val hasAnswers = selectedOptions.values.any { it.isNotEmpty() } || writeIns.values.any { it.isNotBlank() }

    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(
            Modifier.fillMaxWidth().imePadding().verticalScroll(rememberScrollState())
                .padding(start = 20.dp, end = 20.dp, bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("AI 正在等待你的回答", style = MaterialTheme.typography.headlineSmall)
            Text("对话：$conversation", style = MaterialTheme.typography.labelLarge)
            if (questions.isEmpty()) Text(event.approvalDetails().summary, style = MaterialTheme.typography.titleMedium)
            questions.forEachIndexed { index, question ->
                if (index > 0) HorizontalDivider()
                Text(question.text, style = MaterialTheme.typography.titleMedium)
                if (question.options.isNotEmpty()) {
                    Text(
                        if (question.multiSelect) "可选择多项" else "请选择一项",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        val choices = selectedOptions[index].orEmpty()
                        question.options.forEach { option ->
                            FilterChip(
                                selected = option.id in choices,
                                onClick = {
                                    selectedOptions[index] = when {
                                        option.id in choices -> choices - option.id
                                        question.multiSelect -> choices + option.id
                                        else -> setOf(option.id)
                                    }
                                },
                                enabled = enabled,
                                label = { Text(option.text) },
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                    }
                }
                OutlinedTextField(
                    value = writeIns[index].orEmpty(),
                    onValueChange = { writeIns[index] = it },
                    label = { Text("其他回答 / 自定义补充") },
                    enabled = enabled,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            if (error != null) Text(error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
            Button(
                onClick = {
                    onSubmit(questions.mapIndexed { index, question ->
                        val choices = selectedOptions[index].orEmpty().toList()
                        val writeIn = writeIns[index]?.takeIf(String::isNotBlank)
                        AskQuestionAnswer(
                            question = question.text,
                            selectedOptionIds = choices.takeIf { it.isNotEmpty() },
                            writeInResponse = writeIn,
                            skipped = choices.isEmpty() && writeIn == null,
                        )
                    })
                },
                enabled = enabled && hasAnswers,
                modifier = Modifier.fillMaxWidth(),
            ) { Text("提交选择") }
            OutlinedButton(onClick = onCancel, enabled = enabled, modifier = Modifier.fillMaxWidth()) {
                Text("跳过 / 取消")
            }
        }
    }
}
