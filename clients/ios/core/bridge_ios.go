//go:build cgo

package main

/*
#include <stdlib.h>
*/
import "C"
import (
	"strings"
	"unsafe"

	"github.com/metacubex/mihomo/constant"
)

//export EgresscopeStartDaemon
func EgresscopeStartDaemon(dataDir *C.char, coreDir *C.char, ipcPort C.int, isExtension C.int) *C.char {
	res := startDaemon(C.GoString(dataDir), C.GoString(coreDir), int(ipcPort), int(isExtension) != 0)
	return C.CString(res)
}

//export EgresscopeStopDaemon
func EgresscopeStopDaemon() {
	stopDaemon()
}

//export EgresscopeAttachVpnFd
func EgresscopeAttachVpnFd(masterFD C.int) *C.char {
	res := attachVpnFd(int(masterFD))
	return C.CString(res)
}

//export EgresscopeDetachVpnFd
func EgresscopeDetachVpnFd() *C.char {
	res := detachVpnFd()
	return C.CString(res)
}

//export EgresscopeFreeString
func EgresscopeFreeString(ptr *C.char) {
	if ptr != nil {
		C.free(unsafe.Pointer(ptr))
	}
}

//export EgresscopeVersion
func EgresscopeVersion() *C.char {
	v := strings.TrimSpace(constant.Version)
	if v == "" || v == "unknown version" {
		v = "v1.19.34"
	}
	return C.CString(v)
}
