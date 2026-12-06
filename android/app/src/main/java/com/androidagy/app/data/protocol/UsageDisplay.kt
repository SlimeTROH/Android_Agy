package com.androidagy.app.data.protocol

import java.util.Locale
import kotlin.math.abs

object UsageDisplay {
    fun tokens(value: Long?): String? = when {
        value == null || value < 0 -> null
        value >= 1_000_000 -> "${decimal(value / 1_000_000.0)}M"
        value >= 1_000 -> "${decimal(value / 1_000.0)}K"
        else -> value.toString()
    }

    fun rate(value: Double?): String? = value?.takeIf { it.isFinite() && it >= 0 }
        ?.let { "${decimal(it)} tok/s" }

    fun duration(value: Long?): String? = when {
        value == null || value <= 0 -> null
        value < 1_000 -> "$value ms"
        else -> "${decimal(value / 1_000.0)} s"
    }

    fun percent(value: Double?): String? = value?.takeIf { it.isFinite() && it >= 0 }
        ?.let { "${decimal(it)}%" }

    fun overallCacheHitPercent(usage: SessionUsage?): Double? {
        usage ?: return null
        val total = usage.cumulative ?: return usage.latest?.cacheHitPercent
        total.cacheHitPercent?.let { return it }

        val input = total.inputTokens?.takeIf { it >= 0 }
        val read = total.cachedReadTokens?.takeIf { it >= 0 }
        val write = total.cachedWriteTokens?.coerceAtLeast(0) ?: 0
        val exclusivePrompt = (input ?: 0).toDouble() + (read ?: 0) + write
        if (exclusivePrompt == 0.0) return usage.latest?.cacheHitPercent
        if (read == null) return null

        var prompt = exclusivePrompt
        val reported = total.totalTokens ?: 0
        if (reported > 0 && input != null && read in 1L..input) {
            // Older Bridges may report provider input that already includes cached tokens.
            val output = total.outputTokens?.coerceAtLeast(0) ?: 0
            val thought = total.thoughtTokens?.coerceAtLeast(0) ?: 0
            val inclusiveDifference = abs(input.toDouble() + output + thought - reported)
            val exclusiveDifference = abs(exclusivePrompt + output + thought - reported)
            if (inclusiveDifference < exclusiveDifference) prompt = input.toDouble()
        }
        return (read / prompt * 100).coerceIn(0.0, 100.0)
    }

    fun contextRatio(usage: UsageMetrics?): Double? {
        val context = usage?.contextTokens?.takeIf { it >= 0 } ?: return null
        val window = usage.contextWindow?.takeIf { it > 0 } ?: return null
        return context.toDouble() / window
    }

    fun context(usage: UsageMetrics?): String? {
        val used = tokens(usage?.contextTokens)
        val window = tokens(usage?.contextWindow?.takeIf { it > 0 }) ?: return used
        val ratio = contextRatio(usage) ?: return "-- / $window"
        return "$used / $window · ${percent(ratio * 100)}"
    }

    fun footer(usage: UsageMetrics?): String? {
        return listOfNotNull(
            rate(usage?.tokensPerSecond),
            percent(usage?.cacheHitPercent)?.let { "缓存 $it" },
            tokens(usage?.contextTokens)?.let { "上下文 $it" },
            tokens(usage?.outputTokens)?.let { "输出 $it" },
        ).takeIf { it.isNotEmpty() }?.joinToString(" · ")
    }

    private fun decimal(value: Double): String = String.format(Locale.ROOT, "%.1f", value)
}
