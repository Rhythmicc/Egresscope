package com.egresscope.android

import com.egresscope.android.data.DaemonStatus
import com.egresscope.android.data.ProxyNode
import com.egresscope.android.data.TailscalePingResult
import com.egresscope.android.ui.screens.buildTailscaleUpstreamOptions
import com.egresscope.android.ui.screens.normalizeTailscaleUpstream
import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TailscaleModelsTest {
    private val json = Json {
        ignoreUnknownKeys = true
        coerceInputValues = true
    }

    @Test
    fun decodesGoStatusWithAuthUrlAndPeers() {
        val raw = """
            {
              "running": true,
              "mode": "android",
              "tailscale": {
                "enabled": true,
                "state": "needs_login",
                "loginState": "ready",
                "authUrl": "https://headscale.example.com/register/hskey-authreq-abc123",
                "loginError": "",
                "tailnetName": "example-tailnet",
                "magicDnsSuffix": "lan.example.com",
                "hostname": "android-phone",
                "effectiveUpstream": "DIRECT",
                "tailscaleIp": "100.64.0.12",
                "self": {
                  "id": "self-1",
                  "name": "android-phone",
                  "dnsName": "android-phone.lan.example.com",
                  "addrs": ["100.64.0.12", "fd7a:115c:a1e0::12"],
                  "os": "android",
                  "online": true,
                  "exitOption": false,
                  "isExitNode": false
                },
                "exitNode": "peer-exit-1",
                "peers": [
                  {
                    "id": "peer-exit-1",
                    "name": "hk-gateway",
                    "dnsName": "hk-gateway.lan.example.com",
                    "addrs": ["fd7a:115c:a1e0::1", "100.64.0.1"],
                    "os": "linux",
                    "online": true,
                    "exitOption": true,
                    "isExitNode": true,
                    "routes": ["192.168.31.0/24"]
                  }
                ],
                "onlineCount": 1,
                "message": "waiting for login"
              }
            }
        """.trimIndent()

        val status = json.decodeFromString<DaemonStatus>(raw)
        val ts = status.tailscale
        assertTrue(ts.enabled)
        assertEquals("needs_login", ts.state)
        assertEquals("ready", ts.loginState)
        assertEquals("https://headscale.example.com/register/hskey-authreq-abc123", ts.authUrl)
        assertEquals("android-phone", ts.hostname)
        assertEquals("android-phone.lan.example.com", ts.selfDisplayName)
        assertEquals("waiting for login", ts.displayError)
        assertNotNull(ts.self)
        assertEquals("100.64.0.12", ts.self!!.ip)

        assertEquals(1, ts.peers.size)
        val peer = ts.peers.first()
        assertEquals("peer-exit-1", peer.id)
        assertEquals("100.64.0.1", peer.ip)
        assertTrue(peer.exitOption)
        assertTrue(peer.isExitNode)
        assertEquals(listOf("192.168.31.0/24"), peer.routes)
    }

    @Test
    fun decodesGoPingResult() {
        val okRaw = """{"target":"100.64.0.1","latencyMs":18.4,"path":"direct","via":"direct (203.0.113.1:41641)"}"""
        val okRes = json.decodeFromString<TailscalePingResult>(okRaw)
        assertTrue(okRes.ok)
        assertEquals("100.64.0.1", okRes.target)
        assertEquals(18.4, okRes.latencyMs, 0.01)
        assertEquals("direct", okRes.path)

        val errRaw = """{"target":"100.64.0.9","latencyMs":0,"path":"","error":"peer offline"}"""
        val errRes = json.decodeFromString<TailscalePingResult>(errRaw)
        assertFalse(errRes.ok)
        assertEquals("peer offline", errRes.error)
    }

    @Test
    fun decodesOrthogonalProxyAndTailscaleScope() {
        val tsOnlyRaw = """
            {
              "running": true,
              "proxyRunning": false,
              "tunScope": "tailscale",
              "settings": { "proxyEnabled": false, "tailscale": { "enabled": true } },
              "activeProfileIds": ["sub-1"],
              "tailscale": { "enabled": true, "state": "connected", "tailscaleIp": "100.64.0.12" }
            }
        """.trimIndent()
        val tsOnly = json.decodeFromString<DaemonStatus>(tsOnlyRaw)
        assertTrue(tsOnly.running)
        assertFalse(tsOnly.proxyRunning)
        assertFalse(tsOnly.settings.proxyEnabled)
        assertEquals("tailscale", tsOnly.tunScope)
        assertTrue(tsOnly.hasActiveProfile)
        assertTrue(tsOnly.isTailscaleOnlyScope)

        val fullRaw = """
            {
              "running": true,
              "proxyRunning": true,
              "tunScope": "full",
              "settings": { "proxyEnabled": true, "tailscale": { "enabled": true } },
              "activeProfileIds": ["sub-1"],
              "tailscale": { "enabled": true, "state": "connected", "tailscaleIp": "100.64.0.12" }
            }
        """.trimIndent()
        val full = json.decodeFromString<DaemonStatus>(fullRaw)
        assertTrue(full.proxyRunning)
        assertTrue(full.settings.proxyEnabled)
        assertFalse(full.isTailscaleOnlyScope)
    }

    @Test
    fun buildsTailscaleUpstreamOptionsMatchingMacSemantics() {
        assertEquals("", normalizeTailscaleUpstream(""))
        assertEquals("", normalizeTailscaleUpstream("  direct  "))
        assertEquals("🇺🇸 美国", normalizeTailscaleUpstream(" 🇺🇸 美国 "))

        val proxies = mapOf(
            "GLOBAL" to ProxyNode(name = "GLOBAL", type = "Selector"),
            "🌐 Tailscale" to ProxyNode(name = "🌐 Tailscale", type = "Selector"),
            "🛑 全球拦截" to ProxyNode(name = "🛑 全球拦截", type = "Selector"),
            "🍃 应用净化" to ProxyNode(name = "🍃 应用净化", type = "Selector"),
            "🇺🇸 美国" to ProxyNode(name = "🇺🇸 美国", type = "Selector"),
            "🇯🇵 日本" to ProxyNode(name = "🇯🇵 日本", type = "Selector"),
            "🇺🇸 美国最佳" to ProxyNode(name = "🇺🇸 美国最佳", type = "URLTest"),
        )
        val opts = buildTailscaleUpstreamOptions(proxies, "CUSTOM_GROUP")
        assertEquals("" to "直连 (DIRECT)", opts[0])
        assertEquals("🚀 节点选择" to "🚀 节点选择", opts[1])
        assertEquals("🔧 手动切换" to "🔧 手动切换", opts[2])

        val values = opts.map { it.first }
        assertTrue("🇺🇸 美国" in values)
        assertTrue("🇯🇵 日本" in values)
        assertTrue("CUSTOM_GROUP" in values)
        assertFalse("GLOBAL" in values)
        assertFalse("🌐 Tailscale" in values)
        assertFalse("🛑 全球拦截" in values)
        assertFalse("🍃 应用净化" in values)
        assertFalse("🇺🇸 美国最佳" in values)

        val directOpts = buildTailscaleUpstreamOptions(proxies, "DIRECT")
        assertFalse("DIRECT" in directOpts.map { it.first })
    }
}
