package com.egresscope.android.core

interface SocketProtector {
    fun protect(fd: Int): Boolean
}

object NativeBridge {
    init {
        System.loadLibrary("egresscope")
    }

    @JvmStatic
    external fun nativeStartDaemon(dataDir: String, coreDir: String, ipcPort: Int): String

    @JvmStatic
    external fun nativeStopDaemon()

    @JvmStatic
    external fun nativeAttachVpnFd(masterFd: Int): String

    @JvmStatic
    external fun nativeDetachVpnFd(): String

    @JvmStatic
    external fun nativeSetProtectCallback(protector: SocketProtector?)
}
