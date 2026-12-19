//go:build android && cgo

package main

/*
#include "jni_bridge.h"
#include <stdlib.h>
*/
import "C"
import "unsafe"

func init() {
	SetSocketProtectFunc(func(fd int) bool {
		return C.egresscope_call_protect(C.int(fd)) != 0
	})
}

//export egresscope_start_daemon
func egresscope_start_daemon(dataDir *C.char, coreDir *C.char, ipcPort C.int) *C.char {
	resp := startDaemon(C.GoString(dataDir), C.GoString(coreDir), int(ipcPort))
	return C.CString(resp)
}

//export egresscope_stop_daemon
func egresscope_stop_daemon() {
	stopDaemon()
}

//export egresscope_attach_vpn_fd
func egresscope_attach_vpn_fd(masterFD C.int) *C.char {
	resp := attachVpnFd(int(masterFD))
	return C.CString(resp)
}

//export egresscope_detach_vpn_fd
func egresscope_detach_vpn_fd() *C.char {
	resp := detachVpnFd()
	return C.CString(resp)
}

//export egresscope_free_string
func egresscope_free_string(ptr *C.char) {
	if ptr != nil {
		C.free(unsafe.Pointer(ptr))
	}
}
