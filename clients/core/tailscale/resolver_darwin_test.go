//go:build darwin

package tailscale

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolverManagerSyncPreservesUserFilesAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	userFile := filepath.Join(dir, "corp.local")
	userContent := "# Custom corp resolver\nnameserver 10.0.0.53\n"
	if err := os.WriteFile(userFile, []byte(userContent), 0o644); err != nil {
		t.Fatal(err)
	}

	rm := NewResolverManager(dir, nil)

	// Initial sync creates managed files and refuses to overwrite userFile.
	if err := rm.Sync(true, 53001, []string{"ts.net", "Example.TS.Net.", "corp.local", "../bad", "singlelabel"}); err != nil {
		t.Fatalf("Sync failed: %v", err)
	}

	gotTS, err := os.ReadFile(filepath.Join(dir, "ts.net"))
	if err != nil {
		t.Fatalf("expected ts.net resolver file: %v", err)
	}
	if !strings.Contains(string(gotTS), "port 53001") || !strings.Contains(string(gotTS), resolverMarker) {
		t.Fatalf("unexpected ts.net content: %q", string(gotTS))
	}

	if _, err := os.Stat(filepath.Join(dir, "example.ts.net")); err != nil {
		t.Fatalf("expected example.ts.net resolver file: %v", err)
	}
	gotUser, err := os.ReadFile(userFile)
	if err != nil || string(gotUser) != userContent {
		t.Fatalf("user file was modified: %q err=%v", string(gotUser), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "singlelabel")); !os.IsNotExist(err) {
		t.Fatalf("expected single-label domain skipped")
	}

	// Update port and remove example.ts.net.
	if err := rm.Sync(true, 53002, []string{"ts.net"}); err != nil {
		t.Fatalf("second Sync failed: %v", err)
	}
	gotTS2, _ := os.ReadFile(filepath.Join(dir, "ts.net"))
	if !strings.Contains(string(gotTS2), "port 53002") {
		t.Fatalf("expected updated port 53002, got %q", string(gotTS2))
	}
	if _, err := os.Stat(filepath.Join(dir, "example.ts.net")); !os.IsNotExist(err) {
		t.Fatalf("expected stale example.ts.net removed")
	}

	// Cleanup removes managed files and keeps userFile untouched.
	if err := rm.Cleanup(); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ts.net")); !os.IsNotExist(err) {
		t.Fatalf("expected ts.net removed on cleanup")
	}
	gotUserAfter, err := os.ReadFile(userFile)
	if err != nil || string(gotUserAfter) != userContent {
		t.Fatalf("user file altered after cleanup: %q err=%v", string(gotUserAfter), err)
	}
}
