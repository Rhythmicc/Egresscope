package com.egresscope.android.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import androidx.core.app.NotificationCompat
import com.egresscope.android.MainActivity
import com.egresscope.android.R
import com.egresscope.android.core.DaemonController
import com.egresscope.android.core.NativeBridge
import com.egresscope.android.core.SocketProtector
import com.egresscope.android.data.DaemonClient
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

class EgresscopeVpnService : VpnService() {
    companion object {
        const val ACTION_START = "com.egresscope.android.action.START_VPN"
        const val ACTION_STOP = "com.egresscope.android.action.STOP_VPN"
        private const val CHANNEL_ID = "egresscope_vpn_channel"
        private const val NOTIFICATION_ID = 1001

        // Bypass system & OEM package installers / install-time cloud security verifiers from the
        // VPN tunnel so an in-place APK upgrade never deadlocks when PackageManager freezes Egresscope.
        internal val SYSTEM_INSTALLER_BYPASS_PACKAGES = listOf(
            "com.android.packageinstaller",
            "com.google.android.packageinstaller",
            "com.miui.packageinstaller",
            "com.miui.securitycenter",
            "com.oplus.appdetail",
            "com.coloros.appmanager",
            "com.vivo.appfilter",
            "com.bbk.appstore",
            "com.huawei.appmarket",
            "com.huawei.systemmanager",
            "com.samsung.android.packageinstaller",
        )

        fun start(context: Context) {
            val intent = Intent(context, EgresscopeVpnService::class.java).apply {
                action = ACTION_START
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent)
            } else {
                context.startService(intent)
            }
        }

        fun stop(context: Context) {
            val intent = Intent(context, EgresscopeVpnService::class.java).apply {
                action = ACTION_STOP
            }
            context.startService(intent)
        }
    }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val vpnMutex = Mutex()
    @Volatile
    private var vpnInterface: ParcelFileDescriptor? = null
    @Volatile
    private var activeClient: DaemonClient? = null
    private var networkMonitor: NetworkHandoverMonitor? = null
    private var dozeObserver: DozeSuspendObserver? = null

    override fun onCreate() {
        super.onCreate()
        ensureNotificationChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                scope.launch {
                    vpnMutex.withLock {
                        stopVpnTunnelLocked()
                    }
                    withContext(Dispatchers.Main) {
                        stopForeground(STOP_FOREGROUND_REMOVE)
                        stopSelf()
                    }
                }
                return START_NOT_STICKY
            }
            ACTION_START -> {
                startForegroundCompat(buildNotification("正在连接 Egresscope 隧道…"))
                scope.launch {
                    val started = vpnMutex.withLock {
                        startVpnTunnelLocked()
                    }
                    if (!started) {
                        withContext(Dispatchers.Main) {
                            stopForeground(STOP_FOREGROUND_REMOVE)
                            stopSelf()
                        }
                    }
                }
                return START_NOT_STICKY
            }
            else -> {
                // Never auto-connect on OS service restarts (intent == null) or unknown intents.
                stopSelf()
                return START_NOT_STICKY
            }
        }
    }

    private suspend fun startVpnTunnelLocked(): Boolean {
        if (vpnInterface != null) {
            DaemonController.setVpnState(active = true, busy = false)
            return true
        }
        DaemonController.setVpnError(null)
        DaemonController.setVpnState(active = false, busy = true)

        val info = DaemonController.ensureStarted(this@EgresscopeVpnService)
        if (!info.running) {
            DaemonController.setVpnError(info.error ?: "本地内核启动失败")
            DaemonController.setVpnState(active = false, busy = false)
            return false
        }

        NativeBridge.nativeSetProtectCallback(object : SocketProtector {
            override fun protect(fd: Int): Boolean = this@EgresscopeVpnService.protect(fd)
        })

        val client = DaemonClient(info.port, info.token)
        activeClient = client
        val status = runCatching { client.getStatus() }.getOrNull()
        val tailscaleOnly = status != null && status.isTailscaleOnlyScope

        val builder = Builder()
            .setSession("Egresscope")
            .setMtu(9000)
            .addAddress("198.18.0.1", 30)
            .addDnsServer("198.18.0.2")

        if (tailscaleOnly && status != null) {
            builder.addRoute("100.64.0.0", 10)
            builder.addRoute("100.100.100.100", 32)
            builder.addRoute("198.18.0.2", 32)
            val extraCidrs = status.tailscale.peers.flatMap { it.routes } + status.settings.tailscale.extraRoutes
            extraCidrs.map { it.trim() }.distinct().forEach { entry ->
                val parts = entry.split("/")
                val ip = parts[0]
                if (!ip.contains(':') && ip.matches(Regex("""^\d{1,3}(\.\d{1,3}){3}$"""))) {
                    val prefix = if (parts.size == 2) parts[1].toIntOrNull() ?: 32 else 32
                    if (prefix in 1..32) {
                        runCatching { builder.addRoute(ip, prefix) }
                    }
                }
            }
            builder.addSearchDomain("ts.net")
            if (status.tailscale.magicDnsSuffix.isNotBlank()) {
                builder.addSearchDomain(status.tailscale.magicDnsSuffix.trim('.'))
            }
        } else {
            builder.addRoute("0.0.0.0", 0)
        }

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            builder.setMetered(false)
        }
        runCatching {
            builder.addDisallowedApplication(packageName)
        }
        for (installerPkg in SYSTEM_INSTALLER_BYPASS_PACKAGES) {
            runCatching {
                builder.addDisallowedApplication(installerPkg)
            }
        }

        val pfd = runCatching { builder.establish() }.getOrNull()
        if (pfd == null) {
            NativeBridge.nativeSetProtectCallback(null)
            DaemonController.setVpnError("建立系统 VPN 隧道失败（未获授权或被占用）")
            DaemonController.setVpnState(active = false, busy = false)
            return false
        }
        vpnInterface = pfd

        val res = DaemonController.attachVpnFd(pfd.fd)
        if (!res.ok) {
            runCatching { DaemonController.detachVpnFd() }
            NativeBridge.nativeSetProtectCallback(null)
            runCatching { pfd.close() }
            vpnInterface = null
            DaemonController.setVpnError(res.error.ifBlank { "TUN 隧道启动失败" })
            DaemonController.setVpnState(active = false, busy = false)
            return false
        }

        DaemonController.setVpnState(active = true, busy = false)
        startLifecycleMonitors(client)
        updateNotification(if (tailscaleOnly) "已连接 · 仅 Tailscale 组网运行中" else "已连接 · 代理与内置 Tailscale 运行中")
        return true
    }

    private fun startLifecycleMonitors(client: DaemonClient) {
        stopLifecycleMonitors()
        val netMon = NetworkHandoverMonitor(
            vpnService = this,
            scope = scope,
            onNetworkChanged = { networkKey ->
                runCatching { client.notifyNetworkChanged(networkKey) }
                runCatching { client.checkServices() }
            },
        )
        netMon.start()
        networkMonitor = netMon

        val doze = DozeSuspendObserver(
            context = this,
            scope = scope,
            onSuspendChanged = { suspended ->
                runCatching { client.setSuspended(suspended) }
            },
            onTrimMemory = {
                runCatching { client.trimMemory() }
            },
        )
        doze.start()
        dozeObserver = doze
    }

    private fun stopLifecycleMonitors() {
        networkMonitor?.stop()
        networkMonitor = null
        dozeObserver?.stop()
        dozeObserver = null
    }

    private fun stopVpnTunnelLocked() {
        stopLifecycleMonitors()
        activeClient = null
        val current = vpnInterface
        vpnInterface = null
        DaemonController.setVpnState(active = false, busy = true)
        try {
            runCatching { DaemonController.detachVpnFd() }
        } finally {
            NativeBridge.nativeSetProtectCallback(null)
            if (current != null) {
                runCatching { current.close() }
            }
            DaemonController.setVpnState(active = false, busy = false)
        }
    }

    override fun onTrimMemory(level: Int) {
        super.onTrimMemory(level)
        if (level >= TRIM_MEMORY_RUNNING_LOW) {
            val c = activeClient
            if (c != null) {
                scope.launch { runCatching { c.trimMemory() } }
            }
        }
    }

    override fun onRevoke() {
        scope.launch {
            vpnMutex.withLock {
                stopVpnTunnelLocked()
            }
            withContext(Dispatchers.Main) {
                stopForeground(STOP_FOREGROUND_REMOVE)
                stopSelf()
            }
        }
        super.onRevoke()
    }

    override fun onDestroy() {
        runBlocking(Dispatchers.IO) {
            withTimeoutOrNull(1500L) {
                vpnMutex.withLock {
                    stopVpnTunnelLocked()
                }
            }
        }
        // Guarantee kernel tun0 ParcelFileDescriptor is closed immediately even if mutex/JNI timed out.
        vpnInterface?.let { leftover ->
            vpnInterface = null
            NativeBridge.nativeSetProtectCallback(null)
            runCatching { leftover.close() }
        }
        DaemonController.setVpnState(active = false, busy = false)
        stopForeground(STOP_FOREGROUND_REMOVE)
        scope.cancel()
        super.onDestroy()
    }

    private fun ensureNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val nm = getSystemService(NotificationManager::class.java)
            if (nm.getNotificationChannel(CHANNEL_ID) == null) {
                val ch = NotificationChannel(
                    CHANNEL_ID,
                    "Egresscope VPN 隧道",
                    NotificationManager.IMPORTANCE_LOW,
                ).apply {
                    description = "保持 Egresscope 代理与内置 Tailscale 后台隧道活跃"
                }
                nm.createNotificationChannel(ch)
            }
        }
    }

    private fun startForegroundCompat(notification: Notification) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun updateNotification(text: String) {
        val nm = getSystemService(NotificationManager::class.java)
        nm.notify(NOTIFICATION_ID, buildNotification(text))
    }

    private fun buildNotification(contentText: String): Notification {
        val openIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java).apply {
                flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
            },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val stopIntent = PendingIntent.getService(
            this,
            1,
            Intent(this, EgresscopeVpnService::class.java).apply { action = ACTION_STOP },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_tile_egresscope)
            .setContentTitle("Egresscope")
            .setContentText(contentText)
            .setOngoing(true)
            .setContentIntent(openIntent)
            .addAction(0, "断开", stopIntent)
            .build()
    }
}
