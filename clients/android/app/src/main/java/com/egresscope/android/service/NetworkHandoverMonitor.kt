package com.egresscope.android.service

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.VpnService
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * Tracks the active physical (non-VPN) network, updates VpnService underlying networks,
 * and triggers debounced network-handover flushes + smart routing bucket switches.
 */
class NetworkHandoverMonitor(
    private val vpnService: VpnService,
    private val scope: CoroutineScope,
    private val onNetworkChanged: suspend (networkKey: String) -> Unit,
) {
    private val cm = vpnService.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
    private var registered = false
    @Volatile
    private var lastToken: String? = null
    private var debounceJob: Job? = null

    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            updateUnderlying(network)
        }

        override fun onCapabilitiesChanged(network: Network, networkCapabilities: NetworkCapabilities) {
            updateUnderlying(network, networkCapabilities)
        }

        override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) {
            updateUnderlying(network, null, linkProperties)
        }

        override fun onLost(network: Network) {
            val active = cm.activeNetwork
            if (active != null && active != network) {
                val caps = cm.getNetworkCapabilities(active)
                if (caps != null && !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) {
                    updateUnderlying(active, caps)
                    return
                }
            }
            runCatching { vpnService.setUnderlyingNetworks(null) }
        }
    }

    fun start() {
        if (registered) return
        // Seed lastToken before registering so Android's initial sticky callback replay
        // does not trigger a redundant hot-reload right after VPN startup.
        cm.activeNetwork?.let { net ->
            val caps = cm.getNetworkCapabilities(net)
            if (caps != null && !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) {
                runCatching { vpnService.setUnderlyingNetworks(arrayOf(net)) }
                val key = buildNetworkKey(caps, cm.getLinkProperties(net))
                lastToken = buildHandoverToken(net, key)
            }
        }
        val request = NetworkRequest.Builder()
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
            .build()
        runCatching {
            cm.registerNetworkCallback(request, callback)
            registered = true
        }
    }

    fun stop() {
        debounceJob?.cancel()
        debounceJob = null
        if (!registered) return
        registered = false
        runCatching { cm.unregisterNetworkCallback(callback) }
    }

    private fun updateUnderlying(
        network: Network,
        knownCaps: NetworkCapabilities? = null,
        knownLink: LinkProperties? = null,
    ) {
        val caps = knownCaps ?: cm.getNetworkCapabilities(network) ?: return
        if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) return
        val link = knownLink ?: cm.getLinkProperties(network)
        runCatching { vpnService.setUnderlyingNetworks(arrayOf(network)) }

        val key = buildNetworkKey(caps, link)
        val token = buildHandoverToken(network, key)
        if (token == lastToken) return
        lastToken = token

        debounceJob?.cancel()
        debounceJob = scope.launch {
            delay(450L)
            runCatching { onNetworkChanged(key) }
        }
    }

    private fun buildNetworkKey(
        caps: NetworkCapabilities,
        link: LinkProperties?,
    ): String {
        val transport = when {
            caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "wifi"
            caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "cell"
            caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "eth"
            else -> "other"
        }
        val iface = link?.interfaceName.orEmpty().ifBlank { "net" }
        val dnsAndDomain = (link?.dnsServers?.mapNotNull { it.hostAddress }?.sorted()?.joinToString(",").orEmpty()) +
            "|" + link?.domains.orEmpty()
        val sig = (dnsAndDomain.hashCode().toLong() and 0xffffffffL).toString(16)
        return "$transport:$iface:$sig"
    }

    private fun buildHandoverToken(network: Network, key: String): String {
        val handle = runCatching { network.networkHandle }.getOrDefault(0L)
        return "$handle:$key"
    }
}
