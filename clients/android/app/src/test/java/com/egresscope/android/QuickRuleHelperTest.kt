package com.egresscope.android

import com.egresscope.android.data.DaemonStatus
import com.egresscope.android.ui.components.QuickRuleHelper
import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class QuickRuleHelperTest {
    @Test
    fun rootDomainAndIpDetection() {
        assertTrue(QuickRuleHelper.isIPAddress("198.51.100.10"))
        assertTrue(QuickRuleHelper.isIPAddress("2001:db8::1"))
        assertFalse(QuickRuleHelper.isIPAddress("api.github.com"))

        assertEquals("github.com", QuickRuleHelper.suggestedRootDomain("api.github.com"))
        assertEquals("example.co.uk", QuickRuleHelper.suggestedRootDomain("sub.example.co.uk"))
        assertEquals("example.com.cn", QuickRuleHelper.suggestedRootDomain("a.b.example.com.cn"))

        assertEquals(
            "DOMAIN-SUFFIX,github.com,DIRECT",
            QuickRuleHelper.buildRuleExpression("api.github.com", "140.82.114.6", "DIRECT"),
        )
        assertEquals(
            "DOMAIN,api.github.com,DIRECT",
            QuickRuleHelper.buildRuleExpression("api.github.com", "140.82.114.6", "DIRECT", exactDomain = true),
        )
        assertEquals(
            "IP-CIDR,198.51.100.10/32,REJECT,no-resolve",
            QuickRuleHelper.buildRuleExpression("", "198.51.100.10", "REJECT"),
        )
    }

    @Test
    fun daemonStatusDeserializesTolerantly() {
        val json = Json { ignoreUnknownKeys = true; coerceInputValues = true }
        val parsed = json.decodeFromString<DaemonStatus>(
            """
            {
              "running": true,
              "mode": "android",
              "coreVersion": "v1.19.34",
              "tunInterfaceActive": true,
              "rulesSummary": { "customCount": 2, "enabledCustomCount": 1, "ruleSetCount": 37, "enabledRuleSetCount": 37 },
              "unknownFutureField": "ignored"
            }
            """.trimIndent()
        )
        assertTrue(parsed.running)
        assertEquals("android", parsed.mode)
        assertEquals(37, parsed.rulesSummary.ruleSetCount)
        assertEquals(2, parsed.rulesSummary.customCount)
    }
}
