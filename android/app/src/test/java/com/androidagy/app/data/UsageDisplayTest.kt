package com.androidagy.app.data

import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.SessionUsage
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.UsageDisplay
import com.androidagy.app.data.protocol.UsageMetrics
import kotlinx.serialization.decodeFromString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class UsageDisplayTest {
    @Test
    fun usageMetricsDeserializeInSessionAndTimelineWithoutAssumingMissingCounters() {
        val summary = ProtocolJson.decodeFromString<SessionSummary>(
            """{"id":"s","engine":"acp","status":"idle","usage":{"turnCount":2,
                "latest":{"inputTokens":1500,"cachedReadTokens":22000,"cachedWriteTokens":3500,"thoughtTokens":13,
                "outputTokens":1200,"contextTokens":27000,"contextWindow":1000000,"tokensPerSecond":64.2,"cacheHitPercent":90.3},
                "cumulative":{"totalTokens":30000}}}""",
        )
        val usage = requireNotNull(summary.usage)
        val latest = requireNotNull(usage.latest)
        assertEquals(2, usage.turnCount)
        assertEquals(30000L, usage.cumulative?.totalTokens)
        assertEquals(13L, latest.thoughtTokens)
        assertNull(latest.durationMs)
        assertEquals("27.0K / 1.0M · 2.7%", UsageDisplay.context(latest))
        assertEquals("64.2 tok/s · 缓存 90.3% · 上下文 27.0K · 输出 1.2K", UsageDisplay.footer(latest))

        val event = ProtocolJson.decodeFromString<TimelineEvent>(
            """{"type":"done","engine":"desktop","sessionId":"s","outputTokens":15,"usage":{"outputTokens":15,"durationMs":2154}}""",
        )
        assertEquals(15L, event.outputTokens)
        assertEquals("2.2 s", UsageDisplay.duration(event.usage?.durationMs))
        assertEquals("输出 15", UsageDisplay.footer(event.usage))
    }

    @Test
    fun missingContextLimitAndCacheRemainUnavailableWhileRealZeroCanDisplay() {
        val knownContext = UsageMetrics(contextTokens = 27_000)
        assertEquals("27.0K", UsageDisplay.context(knownContext))
        assertNull(UsageDisplay.contextRatio(knownContext))
        assertNull(UsageDisplay.contextRatio(knownContext.copy(contextWindow = 0)))
        assertEquals(0.027, UsageDisplay.contextRatio(knownContext.copy(contextWindow = 1_000_000))!!, 1e-9)
        assertNull(UsageDisplay.footer(UsageMetrics()))
        assertNull(UsageDisplay.percent(null))
        assertEquals("0.0%", UsageDisplay.percent(0.0))
        assertNull(UsageDisplay.rate(Double.NaN))
        assertNull(UsageDisplay.rate(null))
    }

    @Test
    fun overallCachePrefersTheBridgeValueToTheLatestStepOrCounterEstimate() {
        val usage = SessionUsage(
            latest = UsageMetrics(cacheHitPercent = 90.0),
            cumulative = UsageMetrics(inputTokens = 700, cachedReadTokens = 300, cacheHitPercent = 35.0),
        )
        assertEquals(35.0, UsageDisplay.overallCacheHitPercent(usage)!!, 1e-9)
    }

    @Test
    fun overallCacheFallsBackToCumulativeCountersWithEitherInputConvention() {
        val exclusive = UsageMetrics(inputTokens = 50, cachedReadTokens = 40, cachedWriteTokens = 10, outputTokens = 20, totalTokens = 120)
        val inclusive = exclusive.copy(inputTokens = 100)
        assertEquals(40.0, UsageDisplay.overallCacheHitPercent(SessionUsage(cumulative = exclusive))!!, 1e-9)
        assertEquals(40.0, UsageDisplay.overallCacheHitPercent(SessionUsage(cumulative = inclusive))!!, 1e-9)
        assertEquals(0.0, UsageDisplay.overallCacheHitPercent(SessionUsage(cumulative = exclusive.copy(cachedReadTokens = 0)))!!, 1e-9)
    }

    @Test
    fun overallCacheFallsBackToLatestOnlyWhenCumulativePromptIsUnavailable() {
        val usage = SessionUsage(latest = UsageMetrics(cacheHitPercent = 90.0))
        assertEquals(90.0, UsageDisplay.overallCacheHitPercent(usage)!!, 1e-9)
        assertEquals(90.0, UsageDisplay.overallCacheHitPercent(usage.copy(cumulative = UsageMetrics(totalTokens = 120)))!!, 1e-9)
        assertNull(UsageDisplay.overallCacheHitPercent(usage.copy(cumulative = UsageMetrics(inputTokens = 100))))
        assertNull(UsageDisplay.overallCacheHitPercent(null))
    }
}
