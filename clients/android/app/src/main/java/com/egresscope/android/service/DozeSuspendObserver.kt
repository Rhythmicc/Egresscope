package com.egresscope.android.service

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.Build
import android.os.PowerManager
import androidx.core.content.ContextCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * Observes screen-off + Doze idle mode transitions to suspend the Mihomo tunnel safely,
 * resumes immediately when interactive, and forwards OEM memory trim broadcasts.
 */
class DozeSuspendObserver(
    private val context: Context,
    private val scope: CoroutineScope,
    private val onSuspendChanged: suspend (Boolean) -> Unit,
    private val onTrimMemory: suspend () -> Unit,
) {
    companion object {
        private const val ACTION_OEM_TRIM = "itgsa.intent.action.TRIM"
    }

    private val pm = context.getSystemService(Context.POWER_SERVICE) as PowerManager
    private var registered = false
    private var suspended = false
    private var suspendDebounceJob: Job? = null

    private val receiver = object : BroadcastReceiver() {
        override fun onReceive(ctx: Context?, intent: Intent?) {
            when (intent?.action) {
                Intent.ACTION_SCREEN_OFF, PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED -> evaluateDozeState()
                Intent.ACTION_SCREEN_ON, Intent.ACTION_USER_PRESENT -> resumeImmediately()
                ACTION_OEM_TRIM -> scope.launch { runCatching { onTrimMemory() } }
            }
        }
    }

    fun start() {
        if (registered) return
        val filter = IntentFilter().apply {
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(Intent.ACTION_USER_PRESENT)
            addAction(ACTION_OEM_TRIM)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                addAction(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED)
            }
        }
        runCatching {
            ContextCompat.registerReceiver(context, receiver, filter, ContextCompat.RECEIVER_NOT_EXPORTED)
            registered = true
        }
    }

    fun stop() {
        suspendDebounceJob?.cancel()
        suspendDebounceJob = null
        if (!registered) return
        registered = false
        runCatching { context.unregisterReceiver(receiver) }
        if (suspended) {
            suspended = false
            scope.launch { runCatching { onSuspendChanged(false) } }
        }
    }

    private fun evaluateDozeState() {
        val isIdle = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) pm.isDeviceIdleMode else false
        if (!pm.isInteractive && isIdle) {
            if (suspended) return
            suspendDebounceJob?.cancel()
            suspendDebounceJob = scope.launch {
                delay(3000L)
                val stillIdle = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) pm.isDeviceIdleMode else false
                if (!pm.isInteractive && stillIdle && !suspended) {
                    suspended = true
                    runCatching { onSuspendChanged(true) }
                }
            }
        } else {
            resumeImmediately()
        }
    }

    private fun resumeImmediately() {
        suspendDebounceJob?.cancel()
        suspendDebounceJob = null
        if (suspended) {
            suspended = false
            scope.launch { runCatching { onSuspendChanged(false) } }
        }
    }
}
