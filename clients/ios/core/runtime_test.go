package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestIOSStandbyAndExtensionLifecycle(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	coreDir := filepath.Join(tmp, "core")
	_ = os.MkdirAll(coreDir, 0o755)

	// 1. Standby mode (Main App) starts HTTP API without writing runtime.json.
	raw := startDaemon(dataDir, coreDir, 0, false)
	var resp startResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal startResponse: %v (raw=%s)", err, raw)
	}
	if !resp.OK || resp.Port == 0 || resp.Token == "" || resp.Mode != "ios-app" {
		t.Fatalf("unexpected standby startResponse: %+v", resp)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "runtime.json")); !os.IsNotExist(err) {
		t.Fatalf("standby mode must not write runtime.json")
	}

	// Verify /health responds over loopback.
	httpResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", resp.Port))
	if err != nil {
		t.Fatalf("GET /health failed: %v", err)
	}
	_ = httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /health status = %d, want 200", httpResp.StatusCode)
	}

	stopDaemon()

	// 2. Extension mode writes runtime.json and removes it on stopDaemon.
	rawExt := startDaemon(dataDir, coreDir, 0, true)
	var extResp startResponse
	if err := json.Unmarshal([]byte(rawExt), &extResp); err != nil {
		t.Fatalf("unmarshal ext startResponse: %v", err)
	}
	if !extResp.OK || extResp.Mode != "ios-extension" {
		t.Fatalf("unexpected extension startResponse: %+v", extResp)
	}
	rtPath := filepath.Join(dataDir, "runtime.json")
	rtBytes, err := os.ReadFile(rtPath)
	if err != nil {
		t.Fatalf("expected runtime.json to exist in extension mode: %v", err)
	}
	var rt runtimeFileInfo
	if err := json.Unmarshal(rtBytes, &rt); err != nil {
		t.Fatalf("unmarshal runtime.json failed: %v", err)
	}
	if rt.IPCToken != extResp.Token || rt.Mode != "ios-extension" {
		t.Fatalf("runtime.json mismatch: %+v vs %+v", rt, extResp)
	}

	// Detach when no TUN attached should still return ok=true cleanly.
	var det opResponse
	if err := json.Unmarshal([]byte(detachVpnFd()), &det); err != nil || !det.OK {
		t.Fatalf("detachVpnFd unexpected result: %+v err=%v", det, err)
	}

	stopDaemon()
	if _, err := os.Stat(rtPath); !os.IsNotExist(err) {
		t.Fatalf("expected runtime.json removed after extension stopDaemon")
	}
}
