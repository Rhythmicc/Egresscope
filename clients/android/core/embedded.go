package main

import (
	"sync"

	"github.com/Rhythmicc/Egresscope/clients/core/mihomoengine"
	"github.com/Rhythmicc/Egresscope/clients/core/smart"
)

// SocketProtectFunc is invoked for every outbound socket created by Mihomo so Android VpnService.protect(fd) can exempt it.
type SocketProtectFunc func(fd int) bool

var (
	protectMu sync.RWMutex
	protectFn SocketProtectFunc
)

// SetSocketProtectFunc registers the Android VpnService socket protector callback.
func SetSocketProtectFunc(fn SocketProtectFunc) {
	protectMu.Lock()
	protectFn = fn
	protectMu.Unlock()
}

func invokeSocketProtect(fd int) bool {
	protectMu.RLock()
	fn := protectFn
	protectMu.RUnlock()
	if fn == nil {
		return true
	}
	return fn(fd)
}

// NewMihomoEmbeddedEngine creates the shared in-process Mihomo engine configured for Android.
func NewMihomoEmbeddedEngine(appendFn func(source, level, msg string), smartEng *smart.Engine, icmpFwd mihomoengine.ICMPForwarder) *mihomoengine.Engine {
	return mihomoengine.New(mihomoengine.Options{
		AndroidMode:   true,
		SocketProtect: invokeSocketProtect,
		SmartEngine:   smartEng,
		ICMPForwarder: icmpFwd,
		AppendLog:     appendFn,
	})
}
