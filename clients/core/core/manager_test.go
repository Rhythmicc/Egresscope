package core

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Rhythmicc/Egresscope/clients/core/config"
)

func makeMockMMDB(tag string) []byte {
	return append([]byte("EG-MOCK-MMDB-"+tag+"-"), []byte("\xab\xcd\xefMaxMind.com\x00\x01\x02")...)
}

func TestSyncAssetsPreservesExistingGeoIP(t *testing.T) {
	srcDir := t.TempDir()
	dataDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(srcDir, "mihomo"), []byte("#!/bin/sh\necho v1.19.34\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bundledGeo := makeMockMMDB("bundled")
	if err := os.WriteFile(filepath.Join(srcDir, "geoip.metadb"), bundledGeo, 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := config.NewStore(dataDir, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(store, srcDir, -1, -1)

	// 1. Missing target geoip.metadb gets populated from sourceCoreDir.
	if _, err := mgr.SyncAssets(); err != nil {
		t.Fatalf("initial SyncAssets failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dataDir, "core", "geoip.metadb"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, bundledGeo) {
		t.Fatalf("expected initial geoip.metadb to match bundled copy")
	}

	// 2. Newer/custom geoip.metadb must NOT be overwritten on restart/SyncAssets.
	customGeo := makeMockMMDB("user-updated")
	if _, err := mgr.ImportGeoIP(context.Background(), customGeo); err != nil {
		t.Fatalf("ImportGeoIP failed: %v", err)
	}
	if _, err := mgr.SyncAssets(); err != nil {
		t.Fatalf("second SyncAssets failed: %v", err)
	}
	afterSync, err := os.ReadFile(filepath.Join(dataDir, "core", "geoip.metadb"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterSync, customGeo) {
		t.Fatalf("expected SyncAssets to preserve user-updated geoip.metadb, got %q", string(afterSync))
	}
}

func TestValidateImportAndUpdateGeoIPFallback(t *testing.T) {
	if err := ValidateGeoIPDatabase(nil); err == nil {
		t.Fatal("expected error for empty GeoIP payload")
	}
	if err := ValidateGeoIPDatabase([]byte("not-a-valid-mmdb")); err == nil {
		t.Fatal("expected error for invalid GeoIP payload")
	}

	validDB := makeMockMMDB("valid-v1")
	if err := ValidateGeoIPDatabase(validDB); err != nil {
		t.Fatalf("expected valid mock MMDB to pass, got %v", err)
	}

	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(store, "", -1, -1)

	imported := makeMockMMDB("imported")
	st, err := mgr.ImportGeoIP(context.Background(), imported)
	if err != nil {
		t.Fatalf("ImportGeoIP failed: %v", err)
	}
	if !st.Available || st.Size != int64(len(imported)) || !st.GeoAutoUpdate || st.GeoUpdateInterval != 24 {
		t.Fatalf("unexpected GeoIPStatus after import: %+v", st)
	}

	downloaded := makeMockMMDB("downloaded-latest")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(downloaded)
	}))
	defer srv.Close()

	mgr.SetGeoIPURL(srv.URL)
	updatedSt, err := mgr.UpdateGeoIP(context.Background())
	if err != nil {
		t.Fatalf("UpdateGeoIP fallback failed: %v", err)
	}
	if !updatedSt.Available || updatedSt.Size != int64(len(downloaded)) {
		t.Fatalf("unexpected GeoIPStatus after UpdateGeoIP: %+v", updatedSt)
	}
	diskData, err := os.ReadFile(updatedSt.Path)
	if err != nil || !bytes.Equal(diskData, downloaded) {
		t.Fatalf("expected downloaded bytes written atomically to %s, err=%v", updatedSt.Path, err)
	}
}

func TestDetectLANIPAndDefaultTailscaleStatus(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(store, "", -1, -1)
	defer mgr.Close()

	rt := mgr.TailscaleStatus()
	if rt.Enabled || rt.State != "disabled" || rt.EffectiveUpstream != "DIRECT" {
		t.Fatalf("unexpected default TailscaleStatus: %+v", rt)
	}

	// Ensure DetectLANIP returns cleanly without panicking and never returns loopback.
	if lan := DetectLANIP(); lan == "127.0.0.1" {
		t.Fatalf("DetectLANIP must not return loopback")
	}
}

func TestFilteredCoreEnvSetsSafePaths(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:7890")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:7890")
	t.Setenv("SAFE_PATHS", "/stale/path")

	env := filteredCoreEnv("/tmp/egresscope-data")
	var safePaths []string
	for _, kv := range env {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "HTTP_PROXY=") ||
			strings.HasPrefix(upper, "HTTPS_PROXY=") ||
			strings.HasPrefix(upper, "ALL_PROXY=") {
			t.Fatalf("expected proxy env var to be stripped, found %q", kv)
		}
		if strings.HasPrefix(upper, "SAFE_PATHS=") {
			safePaths = append(safePaths, kv)
		}
	}
	if len(safePaths) != 1 || safePaths[0] != "SAFE_PATHS=/tmp/egresscope-data" {
		t.Fatalf("unexpected SAFE_PATHS entries: %v", safePaths)
	}
}

type fakeEmbeddedEngine struct {
	started    int
	reloaded   int
	stopped    int
	tunUpdates int
	tunEnabled bool
	tunFD      int
	tunStack   string
	lastCfg    string
	reloadErr  error
}

func (f *fakeEmbeddedEngine) Start(coreDir, cfgPath, dataDir string) error {
	f.started++
	f.lastCfg = cfgPath
	return nil
}

func (f *fakeEmbeddedEngine) Reload(cfgPath string) error {
	if f.reloadErr != nil {
		return f.reloadErr
	}
	f.reloaded++
	f.lastCfg = cfgPath
	return nil
}

func (f *fakeEmbeddedEngine) UpdateTUN(enabled bool, fd int, stack string) error {
	f.tunUpdates++
	f.tunEnabled = enabled
	f.tunFD = fd
	f.tunStack = stack
	return nil
}

func (f *fakeEmbeddedEngine) Stop() error {
	f.stopped++
	return nil
}

func (f *fakeEmbeddedEngine) Version() string {
	return "v1.19.34-embedded"
}

func TestManagerEmbeddedEngineLifecycle(t *testing.T) {
	store, err := config.NewStore(t.TempDir(), -1, -1)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	mgr := NewManager(store, "", -1, -1)
	defer mgr.Close()

	eng := &fakeEmbeddedEngine{}
	mgr.SetAndroidMode(true)
	mgr.SetEmbeddedEngine(eng)

	// CoreVersion must be reported even in standby mode before Start() is called.
	if standbySt := mgr.Status(); standbySt.Running || standbySt.CoreVersion != "v1.19.34-embedded" {
		t.Fatalf("expected standby CoreVersion from embedded engine before Start, got %+v", standbySt)
	}

	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("embedded Start failed: %v", err)
	}
	st := mgr.Status()
	if !st.Running || st.CoreVersion != "v1.19.34-embedded" || eng.started != 1 {
		t.Fatalf("unexpected embedded status after start: %+v eng=%+v", st, eng)
	}

	next := store.GetState()
	next.Settings.Mode = "global"
	if err := mgr.ReloadRenderedConfig(context.Background(), next); err != nil {
		t.Fatalf("embedded ReloadRenderedConfig failed: %v", err)
	}
	if eng.reloaded != 1 {
		t.Fatalf("expected embedded Reload count 1, got %d", eng.reloaded)
	}

	// Verify SetTUNFD and ClearTUNFD use the direct UpdateTUN fast-path without full Reload.
	rPipe, wPipe, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatalf("os.Pipe failed: %v", pipeErr)
	}
	defer rPipe.Close()
	defer wPipe.Close()

	if err := mgr.SetTUNFD(context.Background(), int(rPipe.Fd())); err != nil {
		t.Fatalf("SetTUNFD failed: %v", err)
	}
	if eng.tunUpdates != 1 || !eng.tunEnabled || eng.tunFD <= 0 || eng.reloaded != 1 {
		t.Fatalf("expected direct UpdateTUN attach without full reload: eng=%+v", eng)
	}
	if err := mgr.ClearTUNFD(context.Background()); err != nil {
		t.Fatalf("ClearTUNFD failed: %v", err)
	}
	if eng.tunUpdates != 2 || eng.tunEnabled || eng.tunFD != 0 || eng.reloaded != 1 {
		t.Fatalf("expected direct UpdateTUN detach without full reload: eng=%+v", eng)
	}

	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("embedded Stop failed: %v", err)
	}
	if mgr.Status().Running || eng.stopped != 1 {
		t.Fatalf("expected embedded stopped, got status=%+v eng=%+v", mgr.Status(), eng)
	}
}
