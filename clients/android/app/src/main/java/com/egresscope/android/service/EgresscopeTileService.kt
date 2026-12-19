package com.egresscope.android.service

import android.content.Intent
import android.net.VpnService
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import com.egresscope.android.MainActivity
import com.egresscope.android.core.DaemonController

class EgresscopeTileService : TileService() {
    override fun onStartListening() {
        super.onStartListening()
        syncTileState()
    }

    override fun onClick() {
        super.onClick()
        if (DaemonController.vpnActive.value) {
            EgresscopeVpnService.stop(this)
        } else {
            val prepareIntent = VpnService.prepare(this)
            if (!DaemonController.hasConnectableConfig.value || prepareIntent != null) {
                val launch = Intent(this, MainActivity::class.java).apply {
                    flags = Intent.FLAG_ACTIVITY_NEW_TASK
                }
                startActivityAndCollapse(launch)
            } else {
                EgresscopeVpnService.start(this)
            }
        }
        syncTileState()
    }

    private fun syncTileState() {
        val tile = qsTile ?: return
        val active = DaemonController.vpnActive.value
        tile.state = if (active) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        tile.label = "Egresscope"
        tile.updateTile()
    }
}
