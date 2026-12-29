package com.egresscope.android.data

import kotlinx.serialization.Serializable

@Serializable
data class TailscaleSettings(
    val enabled: Boolean = false,
    val hostname: String = "",
    val authKeyConfigured: Boolean = false,
    val controlUrl: String = "",
    val acceptRoutes: Boolean = true,
    val acceptDns: Boolean = true,
    val exitNode: String = "",
    val exitNodeAllowLan: Boolean = false,
    val ephemeral: Boolean = false,
    val defaultUpstream: String = "DIRECT",
    val extraRoutes: List<String> = emptyList(),
)

@Serializable
data class AppSettings(
    val proxyEnabled: Boolean = false,
    val mode: String = "rule",
    val mixedPort: Int = 7890,
    val allowLan: Boolean = false,
    val systemProxy: Boolean = false,
    val tunEnabled: Boolean = false,
    val tunStack: String = "mixed",
    val logLevel: String = "info",
    val controllerAddr: String = "127.0.0.1:9090",
    val geoAutoUpdate: Boolean = true,
    val geoUpdateInterval: Int = 24,
    val tailscale: TailscaleSettings = TailscaleSettings(),
)

@Serializable
data class GeoIPStatus(
    val available: Boolean = false,
    val fileName: String = "geoip.metadb",
    val path: String = "",
    val size: Long = 0,
    val updatedAt: String? = null,
    val source: String = "",
)

@Serializable
data class ProfileItem(
    val id: String = "",
    val name: String = "",
    val sourceType: String = "subscription",
    val displayUrl: String = "",
    val nodeCount: Int = 0,
    val updatedAt: String = "",
    val uploadBytes: Long = 0,
    val downloadBytes: Long = 0,
    val totalBytes: Long = 0,
    val expireUnix: Long = 0,
)

@Serializable
data class TrafficSample(
    val up: Long = 0,
    val down: Long = 0,
)

@Serializable
data class MeshPeer(
    val id: String = "",
    val name: String = "",
    val dnsName: String = "",
    val addrs: List<String> = emptyList(),
    val os: String = "",
    val online: Boolean = false,
    val exitOption: Boolean = false,
    val isExitNode: Boolean = false,
    val lastSeen: String = "",
    val keyExpiry: String = "",
    val routes: List<String> = emptyList(),
    val rxBytes: Long = 0,
    val txBytes: Long = 0,
) {
    val ip: String
        get() = addrs.firstOrNull { !it.contains(':') } ?: addrs.firstOrNull().orEmpty()
}

@Serializable
data class TailscaleRuntime(
    val enabled: Boolean = false,
    val state: String = "disabled",
    val loginState: String = "",
    val authUrl: String = "",
    val loginError: String = "",
    val tailnetName: String = "",
    val magicDnsSuffix: String = "",
    val hostname: String = "",
    val effectiveUpstream: String = "DIRECT",
    val tailscaleIp: String = "",
    val self: MeshPeer? = null,
    val exitNode: String = "",
    val peers: List<MeshPeer> = emptyList(),
    val onlineCount: Int = 0,
    val message: String = "",
) {
    val displayError: String
        get() = loginError.ifBlank { message }

    val selfDisplayName: String
        get() = self?.dnsName?.ifBlank { null }
            ?: self?.name?.ifBlank { null }
            ?: hostname
}

@Serializable
data class TailscalePingResult(
    val target: String = "",
    val latencyMs: Double = 0.0,
    val path: String = "",
    val via: String = "",
    val error: String = "",
) {
    val ok: Boolean
        get() = error.isBlank() && latencyMs > 0.0
}

@Serializable
data class RulesSummary(
    val customCount: Int = 0,
    val enabledCustomCount: Int = 0,
    val ruleSetCount: Int = 0,
    val enabledRuleSetCount: Int = 0,
)

@Serializable
data class CustomRuleItem(
    val id: String = "",
    val enabled: Boolean = true,
    val content: String = "",
    val placement: String = "before",
    val note: String = "",
)

@Serializable
data class RuleSetItem(
    val id: String = "",
    val name: String = "",
    val url: String = "",
    val policy: String = "",
    val enabled: Boolean = true,
    val interval: Int = 86400,
    val behavior: String = "classical",
    val format: String = "text",
)

@Serializable
data class RulesWorkspace(
    val customRules: List<CustomRuleItem> = emptyList(),
    val ruleSets: List<RuleSetItem> = emptyList(),
    val availablePolicies: List<String> = listOf("🚀 节点选择", "🎯 全球直连", "🛑 全球拦截", "DIRECT", "REJECT"),
    val fallbackRules: List<String> = emptyList(),
    val summary: RulesSummary = RulesSummary(),
)

@Serializable
data class EgressInfo(
    val ip: String = "",
    val country: String = "",
    val countryCode: String = "",
    val org: String = "",
    val viaProxy: Boolean = false,
    val error: String = "",
)

@Serializable
data class ServiceProbeItem(
    val id: String = "",
    val name: String = "",
    val ok: Boolean = false,
    val delayMs: Int = 0,
    val error: String = "",
)

@Serializable
data class ServiceProbesSnapshot(
    val services: List<ServiceProbeItem> = emptyList(),
)

@Serializable
data class DaemonStatus(
    val running: Boolean = false,
    val proxyRunning: Boolean = false,
    val mode: String = "android",
    val daemonVersion: String = "",
    val coreVersion: String = "",
    val lastError: String = "",
    val settings: AppSettings = AppSettings(),
    val activeProfile: ProfileItem? = null,
    val activeProfileIds: List<String> = emptyList(),
    val activeProfiles: List<ProfileItem> = emptyList(),
    val traffic: TrafficSample = TrafficSample(),
    val uploadTotal: Long = 0,
    val downloadTotal: Long = 0,
    val activeConnections: Int = 0,
    val tunInterfaceActive: Boolean = false,
    val tunScope: String = "none",
    val geoip: GeoIPStatus = GeoIPStatus(),
    val lanIp: String = "",
    val tailscale: TailscaleRuntime = TailscaleRuntime(),
    val rulesSummary: RulesSummary = RulesSummary(),
    val egress: EgressInfo = EgressInfo(),
    val services: ServiceProbesSnapshot = ServiceProbesSnapshot(),
) {
    val effectiveActiveProfiles: List<ProfileItem>
        get() = activeProfiles.ifEmpty { listOfNotNull(activeProfile) }

    val hasActiveProfile: Boolean
        get() = effectiveActiveProfiles.isNotEmpty() || activeProfileIds.isNotEmpty()

    val isTailscaleOnlyScope: Boolean
        get() = tailscale.enabled && !(settings.proxyEnabled && hasActiveProfile)
}

@Serializable
data class ProfilesResponse(
    val activeProfileId: String = "",
    val activeProfileIds: List<String> = emptyList(),
    val profiles: List<ProfileItem> = emptyList(),
)

@Serializable
data class DelayEntry(
    val delay: Int = 0,
)

@Serializable
data class ProxyNode(
    val name: String = "",
    val type: String = "",
    val now: String = "",
    val all: List<String> = emptyList(),
    val history: List<DelayEntry> = emptyList(),
) {
    val latestDelay: Int
        get() = history.lastOrNull()?.delay ?: 0
}

@Serializable
data class ProxiesResponse(
    val proxies: Map<String, ProxyNode> = emptyMap(),
)

@Serializable
data class ConnectionMetadata(
    val network: String = "",
    val host: String = "",
    val destinationIP: String = "",
    val destinationPort: String = "",
    val process: String = "",
    val processPath: String = "",
)

@Serializable
data class ConnectionItem(
    val id: String = "",
    val upload: Long = 0,
    val download: Long = 0,
    val chains: List<String> = emptyList(),
    val rule: String = "",
    val rulePayload: String = "",
    val metadata: ConnectionMetadata = ConnectionMetadata(),
)

@Serializable
data class ConnectionsResponse(
    val uploadTotal: Long = 0,
    val downloadTotal: Long = 0,
    val connections: List<ConnectionItem> = emptyList(),
)

@Serializable
data class LogEntry(
    val seq: Long = 0,
    val timestamp: String = "",
    val source: String = "",
    val level: String = "info",
    val message: String = "",
)

@Serializable
data class LogsResponse(
    val logs: List<LogEntry> = emptyList(),
)

@Serializable
data class ApiErrorResponse(
    val error: String = "",
    val code: String = "",
)

@Serializable
data class SmartNodeSnapshot(
    val name: String = "",
    val score: Double = 0.0,
    val ttfbMs: Double = 0.0,
    val dialMs: Double = 0.0,
    val urlTestMs: Int = 0,
    val successRate: Double = 100.0,
    val samples: Long = 0,
    val activeConns: Int = 0,
    val circuitOpen: Boolean = false,
    val cooldownSec: Int = 0,
    val reason: String = "",
    val pinned: Boolean = false,
)

@Serializable
data class SmartSiteSnapshot(
    val site: String = "",
    val preferredNode: String = "",
    val ttfbMs: Double = 0.0,
    val successRate: Double = 100.0,
    val samples: Long = 0,
    val lastUsedAt: String = "",
)

@Serializable
data class SmartGroupSnapshot(
    val name: String = "",
    val activeBest: String = "",
    val pinned: String = "",
    val memberCount: Int = 0,
    val decisions: Long = 0,
    val failovers: Long = 0,
    val siteCount: Int = 0,
    val nodes: List<SmartNodeSnapshot> = emptyList(),
    val sites: List<SmartSiteSnapshot> = emptyList(),
)

@Serializable
data class SmartStatus(
    val algorithm: String = "contextual-bandit-v1",
    val networkKey: String = "",
    val totalDecisions: Long = 0,
    val totalFailovers: Long = 0,
    val trackedSites: Int = 0,
    val telemetryCount: Int = 0,
    val groups: List<SmartGroupSnapshot> = emptyList(),
)

@Serializable
data class RouteTraceStep(
    val stage: String = "",
    val detail: String = "",
    val result: String = "",
)

@Serializable
data class RouteTraceResult(
    val target: String = "",
    val host: String = "",
    val resolvedIp: String = "",
    val dnsMode: String = "",
    val network: String = "tcp",
    val port: Int = 443,
    val sourceIp: String = "",
    val process: String = "",
    val tunnelMode: String = "",
    val matchedRule: String = "",
    val ruleType: String = "",
    val rulePayload: String = "",
    val ruleIndex: Int = 0,
    val rulesChecked: Int = 0,
    val policy: String = "",
    val chains: List<String> = emptyList(),
    val finalOutbound: String = "",
    val outboundType: String = "",
    val supportUdp: Boolean = false,
    val steps: List<RouteTraceStep> = emptyList(),
)
