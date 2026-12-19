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
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch

class EgresscopeVpnService : VpnService() {
    companion object {
        const val ACTION_START = "com.egresscope.android.action.START_VPN"
        const val ACTION_STOP = "com.egresscope.android.action.STOP_VPN"
        private const val CHANNEL_ID = "egresscope_vpn_channel"
        private const val NOTIFICATION_ID = 1001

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
    private var vpnInterface: ParcelFileDescriptor? = null

    override fun onCreate() {
        super.onCreate()
        ensureNotificationChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopVpnTunnel()
                stopSelf()
                return START_NOT_STICKY
            }
            else -> {
                startForegroundCompat(buildNotification("正在连接 Egresscope 隧道…"))
                startVpnTunnel()
                return START_STICKY
            }
        }
    }

    private fun startVpnTunnel() {
        if (vpnInterface != null) {
            DaemonController.setVpnState(active = true, busy = false)
            return
        }
        DaemonController.setVpnState(active = false, busy = true)
        scope.launch {
            val info = DaemonController.ensureStarted(this@EgresscopeVpnService)
            if (!info.running) {
                DaemonController.setVpnState(active = false, busy = false)
                stopSelf()
                return@launch
            }

            NativeBridge.nativeSetProtectCallback(object : SocketProtector {
                override fun protect(fd: Int): Boolean = this@EgresscopeVpnService.protect(fd)
            })

            val builder = Builder()
                .setSession("Egresscope")
                .setMtu(9000)
                .addAddress("198.18.0.1", 30)
                .addRoute("0.0.0.0", 0)
                .addDnsServer("198.18.0.2")

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                builder.setMetered(false)
            }
            runCatching {
                builder.addDisallowedApplication(packageName)
            }

            val pfd = runCatching { builder.establish() }.getOrNull()
            if (pfd == null) {
                DaemonController.setVpnState(active = false, busy = false)
                stopSelf()
                return@launch
            }
            vpnInterface = pfd

            val res = DaemonController.attachVpnFd(pfd.fd)
            if (!res.ok) {
                runCatching { pfd.close() }
                vpnInterface = null
                DaemonController.setVpnState(active = false, busy = false)
                stopSelf()
                return@launch
            }

            DaemonController.setVpnState(active = true, busy = false)
            updateNotification("已连接 · 代理与内置 Tailscale 运行中")
        }
    }

    private fun stopVpnTunnel() {
        DaemonController.setVpnState(active = false, busy = true)
        runCatching { DaemonController.detachVpnFd() }
        NativeBridge.nativeSetProtectCallback(null)
        runCatching { vpnInterface?.close() }
        vpnInterface = null
        DaemonController.setVpnState(active = false, busy = false)
        stopForeground(STOP_FOREGROUND_REMOVE)
    }

    override fun onRevoke() {
        stopVpnTunnel()
        stopSelf()
        super.onRevoke()
    }

    override fun onDestroy() {
        stopVpnTunnel()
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
