package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Rhythmicc/Egresscope/clients/core/smart"
)

func TestMihomoEmbeddedEngineParseAndInvalidRollback(t *testing.T) {
	tmp := t.TempDir()
	coreDir := filepath.Join(tmp, "core")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}

	validCfg := filepath.Join(tmp, "valid.yaml")
	if err := os.WriteFile(validCfg, []byte(`
mixed-port: 0
mode: rule
log-level: silent
tun:
  enable: false
rules:
  - MATCH,DIRECT
`), 0o600); err != nil {
		t.Fatal(err)
	}

	smartEng := smart.NewEngine(smart.EngineOptions{})
	defer smartEng.Close()
	eng := NewMihomoEmbeddedEngine(nil, smartEng, nil)
	if err := eng.Start(coreDir, validCfg, tmp); err != nil {
		t.Fatalf("embedded Start failed: %v", err)
	}
	defer func() { _ = eng.Stop() }()

	if v := eng.Version(); v == "" {
		t.Fatalf("expected non-empty Mihomo version")
	}

	// Reload with invalid YAML must return an error without panicking.
	invalidCfg := filepath.Join(tmp, "invalid.yaml")
	if err := os.WriteFile(invalidCfg, []byte("rules:\n  - INVALID_RULE_TYPE,foo,DIRECT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := eng.Reload(invalidCfg); err == nil {
		t.Fatalf("expected invalid config reload to return an error")
	}

	// Valid reload afterward must still succeed.
	if err := eng.Reload(validCfg); err != nil {
		t.Fatalf("expected valid config reload after failed reload to succeed: %v", err)
	}
}
