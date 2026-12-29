package com.egresscope.android.data

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.net.URLEncoder
import java.util.concurrent.TimeUnit

class DaemonClient(
    private val port: Int,
    private val token: String,
) {
    private val baseUrl = "http://127.0.0.1:$port"
    private val jsonType = "application/json; charset=utf-8".toMediaType()
    private val json = Json {
        ignoreUnknownKeys = true
        coerceInputValues = true
        encodeDefaults = true
    }
    private val client = OkHttpClient.Builder()
        .connectTimeout(5, TimeUnit.SECONDS)
        .readTimeout(25, TimeUnit.SECONDS)
        .writeTimeout(15, TimeUnit.SECONDS)
        .build()

    private suspend inline fun <reified T> request(
        method: String,
        path: String,
        bodyJson: String? = null,
    ): T = withContext(Dispatchers.IO) {
        val reqBody = when {
            bodyJson != null -> bodyJson.toRequestBody(jsonType)
            method == "POST" || method == "PUT" -> "{}".toRequestBody(jsonType)
            else -> null
        }
        val req = Request.Builder()
            .url(baseUrl + path)
            .header("Authorization", "Bearer $token")
            .method(method, reqBody)
            .build()
        client.newCall(req).execute().use { resp ->
            val raw = resp.body?.string().orEmpty()
            if (!resp.isSuccessful) {
                val msg = runCatching { json.decodeFromString<ApiErrorResponse>(raw).error }
                    .getOrDefault(raw.ifBlank { "HTTP ${resp.code}" })
                throw IllegalStateException(msg.ifBlank { "HTTP ${resp.code}" })
            }
            if (T::class == Unit::class) {
                @Suppress("UNCHECKED_CAST")
                return@withContext Unit as T
            }
            json.decodeFromString<T>(raw)
        }
    }

    private fun encodePath(segment: String): String =
        URLEncoder.encode(segment, "UTF-8").replace("+", "%20")

    suspend fun getStatus(): DaemonStatus = request("GET", "/api/v1/status")

    suspend fun getProfiles(): ProfilesResponse = request("GET", "/api/v1/profiles")

    suspend fun addSubscription(name: String, url: String): ProfileItem {
        val payload = buildJsonObject {
            put("name", name)
            put("sourceType", "subscription")
            put("url", url)
        }
        return request("POST", "/api/v1/profiles", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun addLocalYaml(name: String, content: String): ProfileItem {
        val payload = buildJsonObject {
            put("name", name)
            put("sourceType", "local_yaml")
            put("content", content)
        }
        return request("POST", "/api/v1/profiles", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun editProfile(id: String, name: String, url: String? = null): ProfileItem {
        val payload = buildJsonObject {
            put("name", name)
            if (!url.isNullOrBlank()) put("url", url)
        }
        return request("PUT", "/api/v1/profiles/${encodePath(id)}", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun refreshProfile(id: String): ProfileItem =
        request("POST", "/api/v1/profiles/${encodePath(id)}/update")

    suspend fun activateProfile(id: String): Unit =
        request("POST", "/api/v1/profiles/${encodePath(id)}/activate")

    suspend fun toggleProfile(id: String, enabled: Boolean): Unit {
        val payload = buildJsonObject { put("enabled", enabled) }
        request<Unit>("POST", "/api/v1/profiles/${encodePath(id)}/toggle", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun deleteProfile(id: String): Unit =
        request("DELETE", "/api/v1/profiles/${encodePath(id)}")

    suspend fun updateSettings(patch: Map<String, JsonElement>): AppSettings {
        val obj = JsonObject(patch)
        return request("PUT", "/api/v1/settings", json.encodeToString(JsonObject.serializer(), obj))
    }

    suspend fun setMode(mode: String): AppSettings =
        updateSettings(mapOf("mode" to JsonPrimitive(mode)))

    suspend fun getProxies(): ProxiesResponse = request("GET", "/api/v1/proxies")

    suspend fun selectProxy(group: String, target: String) {
        val payload = buildJsonObject { put("name", target) }
        request<Unit>("PUT", "/api/v1/proxies/${encodePath(group)}", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun testGroupDelay(group: String): Map<String, Int> =
        request("GET", "/api/v1/group/${encodePath(group)}/delay?timeout=5000")

    suspend fun getRules(): RulesWorkspace = request("GET", "/api/v1/rules")

    suspend fun addCustomRule(content: String, placement: String, note: String, enabled: Boolean = true): RulesWorkspace {
        val payload = buildJsonObject {
            put("content", content)
            put("placement", placement)
            put("note", note)
            put("enabled", enabled)
        }
        return request("POST", "/api/v1/rules/custom", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun updateCustomRule(id: String, content: String, placement: String, note: String, enabled: Boolean): RulesWorkspace {
        val payload = buildJsonObject {
            put("content", content)
            put("placement", placement)
            put("note", note)
            put("enabled", enabled)
        }
        return request("PUT", "/api/v1/rules/custom/${encodePath(id)}", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun deleteCustomRule(id: String): RulesWorkspace =
        request("DELETE", "/api/v1/rules/custom/${encodePath(id)}")

    suspend fun moveCustomRule(id: String, direction: String): RulesWorkspace {
        val payload = buildJsonObject { put("direction", direction) }
        return request("POST", "/api/v1/rules/custom/${encodePath(id)}/move", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun addRuleSet(item: RuleSetItem): RulesWorkspace =
        request("POST", "/api/v1/rules/sets", json.encodeToString(item))

    suspend fun updateRuleSet(item: RuleSetItem): RulesWorkspace =
        request("PUT", "/api/v1/rules/sets/${encodePath(item.id)}", json.encodeToString(item))

    suspend fun deleteRuleSet(id: String): RulesWorkspace =
        request("DELETE", "/api/v1/rules/sets/${encodePath(id)}")

    suspend fun moveRuleSet(id: String, direction: String): RulesWorkspace {
        val payload = buildJsonObject { put("direction", direction) }
        return request("POST", "/api/v1/rules/sets/${encodePath(id)}/move", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun refreshRuleSets(): RulesWorkspace =
        request("POST", "/api/v1/rules/sets/refresh")

    suspend fun resetRuleSets(): RulesWorkspace =
        request("POST", "/api/v1/rules/sets/reset")

    suspend fun updateTailscale(
        enabled: Boolean,
        hostname: String,
        controlUrl: String,
        authKey: String? = null,
        acceptRoutes: Boolean = true,
        acceptDns: Boolean = true,
        defaultUpstream: String = "",
    ): DaemonStatus {
        val payload = buildJsonObject {
            put("enabled", enabled)
            put("hostname", hostname)
            put("controlUrl", controlUrl)
            if (authKey != null) put("authKey", authKey)
            put("acceptRoutes", acceptRoutes)
            put("acceptDns", acceptDns)
            put("defaultUpstream", defaultUpstream)
        }
        return request("PUT", "/api/v1/tailscale", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun loginTailscale(): DaemonStatus = request("POST", "/api/v1/tailscale/login")

    suspend fun logoutTailscale(): DaemonStatus = request("POST", "/api/v1/tailscale/logout")

    suspend fun setTailscaleExitNode(exitNode: String): DaemonStatus {
        val payload = buildJsonObject { put("exitNode", exitNode) }
        return request("POST", "/api/v1/tailscale/exit-node", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun pingTailscalePeer(addr: String): TailscalePingResult {
        val payload = buildJsonObject { put("addr", addr) }
        return request("POST", "/api/v1/tailscale/ping", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun getConnections(): ConnectionsResponse = request("GET", "/api/v1/connections")

    suspend fun closeConnection(id: String): Unit =
        request("DELETE", "/api/v1/connections/${encodePath(id)}")

    suspend fun closeAllConnections(): Unit =
        request("DELETE", "/api/v1/connections")

    suspend fun getLogs(): LogsResponse = request("GET", "/api/v1/logs?limit=250")

    suspend fun refreshEgress(): EgressInfo = request("POST", "/api/v1/diagnostics/egress/refresh")

    suspend fun checkServices(): ServiceProbesSnapshot = request("POST", "/api/v1/diagnostics/services/check")

    suspend fun updateGeoIP(): GeoIPStatus = request("POST", "/api/v1/geoip/update")

    suspend fun getSmartStatus(): SmartStatus = request("GET", "/api/v1/smart")

    suspend fun resetSmart(group: String? = null): SmartStatus {
        val payload = buildJsonObject { put("group", group.orEmpty()) }
        return request("POST", "/api/v1/smart/reset", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun traceRoute(target: String, network: String = "tcp", port: Int = 443): RouteTraceResult {
        val payload = buildJsonObject {
            put("target", target)
            put("network", network)
            put("port", port)
        }
        return request("POST", "/api/v1/diagnostics/trace", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun notifyNetworkChanged(networkKey: String): Unit {
        val payload = buildJsonObject { put("networkKey", networkKey) }
        request<Unit>("POST", "/api/v1/runtime/network-change", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun setSuspended(suspended: Boolean): Unit {
        val payload = buildJsonObject { put("suspended", suspended) }
        request<Unit>("POST", "/api/v1/runtime/suspend", json.encodeToString(JsonObject.serializer(), payload))
    }

    suspend fun trimMemory(): Unit =
        request("POST", "/api/v1/runtime/trim-memory")
}
