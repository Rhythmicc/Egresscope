package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeLaunchctlRunner struct {
	err error
}

func (f fakeLaunchctlRunner) Run(_ context.Context, _ string, _ ...string) ([]byte, error) {
	return nil, f.err
}

func TestBuildPlistAndScripts(t *testing.T) {
	params := InstallParams{
		AppDaemonBin: "/Applications/Egresscope.app/Contents/MacOS/egresscoped",
		AppCoreDir:   "/Applications/Egresscope.app/Contents/Resources/core",
		DataDir:      "/Users/alice/Library/Application Support/Egresscope",
		OwnerUID:     501,
		OwnerGID:     20,
		IPCPort:      19098,
	}

	plist, err := BuildPlist(params)
	if err != nil {
		t.Fatalf("BuildPlist failed: %v", err)
	}
	for _, want := range []string{
		"<string>com.egresscope.daemon</string>",
		"<string>/Library/Application Support/Egresscope/egresscoped</string>",
		"<string>-mode</string>",
		"<string>service</string>",
		"<string>-owner-uid</string>",
		"<string>501</string>",
		"<string>-ipc-port</string>",
		"<string>19098</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist missing %q:\n%s", want, plist)
		}
	}

	installScript, err := BuildInstallScript(params)
	if err != nil {
		t.Fatalf("BuildInstallScript failed: %v", err)
	}
	for _, want := range []string{
		"launchctl bootout system/com.egresscope.daemon",
		"install -m 0755 -o root -g wheel",
		"install -m 0600 -o root -g wheel '/Applications/Egresscope.app/Contents/Resources/egresscoped.pub' '/Library/Application Support/Egresscope/trusted_keys.pub'",
		"launchctl bootstrap system '/Library/LaunchDaemons/com.egresscope.daemon.plist'",
		"<string>/Users/alice/Library/Application Support/Egresscope</string>",
	} {
		if !strings.Contains(installScript, want) {
			t.Fatalf("installScript missing %q:\n%s", want, installScript)
		}
	}

	uninstallScript := BuildUninstallScript()
	if !strings.Contains(uninstallScript, "launchctl bootout system/com.egresscope.daemon") ||
		!strings.Contains(uninstallScript, "rm -f '/Library/LaunchDaemons/com.egresscope.daemon.plist'") {
		t.Fatalf("unexpected uninstallScript:\n%s", uninstallScript)
	}
}

func TestInspectStatusWithTempPlist(t *testing.T) {
	dir := t.TempDir()
	plist := filepath.Join(dir, "com.egresscope.daemon.plist")
	if err := os.WriteFile(plist, []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := InspectStatusWith(context.Background(), "user", plist, fakeLaunchctlRunner{err: nil})
	if !st.Installed || !st.Loaded || st.RunningMode != "user" {
		t.Fatalf("unexpected loaded status: %+v", st)
	}

	st2 := InspectStatusWith(context.Background(), "user", filepath.Join(dir, "missing.plist"), fakeLaunchctlRunner{err: errors.New("not loaded")})
	if st2.Installed || st2.Loaded {
		t.Fatalf("unexpected missing status: %+v", st2)
	}
}
