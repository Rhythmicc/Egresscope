package com.egresscope.android.update

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.os.Build
import java.io.File

class InstallResultReceiver : BroadcastReceiver() {
    companion object {
        const val EXTRA_APK_PATH = "com.egresscope.android.extra.APK_PATH"
    }

    override fun onReceive(context: Context, intent: Intent) {
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        when (status) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                val confirmIntent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
                } else {
                    @Suppress("DEPRECATION")
                    intent.getParcelableExtra(Intent.EXTRA_INTENT)
                }
                if (confirmIntent != null) {
                    confirmIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    runCatching { context.startActivity(confirmIntent) }
                }
            }
            PackageInstaller.STATUS_SUCCESS -> Unit
            else -> {
                val apkPath = intent.getStringExtra(EXTRA_APK_PATH)
                if (!apkPath.isNullOrBlank()) {
                    val file = File(apkPath)
                    if (file.isFile) {
                        runCatching { context.startActivity(AppUpdater.buildInstallApkIntent(context, file)) }
                    }
                }
            }
        }
    }
}
