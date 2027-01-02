package authorize

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseDaemonBuildNumber(t *testing.T) {
	cases := map[string]int{
		"0.2.3-22": 22,
		"1.0.0-5":  5,
		"dev":      0,
		"":         0,
		"0.2.3":    0,
		"0.2.3-x":  0,
	}
	for in, want := range cases {
		if got := ParseDaemonBuildNumber(in); got != want {
			t.Errorf("ParseDaemonBuildNumber(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestVerifyAndInstallSecurityChecks(t *testing.T) {
	dir := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, wrongPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	candBin := filepath.Join(dir, "cand-egresscoped")
	targetBin := filepath.Join(dir, "installed-egresscoped")
	trustFile := filepath.Join(dir, "trusted_keys.pub")
	if err := os.WriteFile(candBin, []byte("fake-daemon-v22"), 0o755); err != nil {
		t.Fatal(err)
	}

	sig22, pubHex, err := SignBinaryFile(candBin, 22, priv)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Missing trusted_keys.pub -> ErrTrustNotEnrolled.
	if _, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: candBin,
		SigText:          sig22,
		CurrentBuild:     21,
		TargetBinPath:    targetBin,
	}); !errors.Is(err, ErrTrustNotEnrolled) {
		t.Fatalf("expected ErrTrustNotEnrolled, got %v", err)
	}

	if err := os.WriteFile(trustFile, []byte(pubHex), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Valid upgrade 21 -> 22 succeeds atomically.
	gotBuild, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: candBin,
		SigText:          sig22,
		CurrentBuild:     21,
		TargetBinPath:    targetBin,
	})
	if err != nil || gotBuild != 22 {
		t.Fatalf("expected valid upgrade to build 22, got build=%d err=%v", gotBuild, err)
	}

	// 3. Same-build rebuild 22 -> 22 is permitted.
	if gotBuild, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: candBin,
		SigText:          sig22,
		CurrentBuild:     22,
		TargetBinPath:    targetBin,
	}); err != nil || gotBuild != 22 {
		t.Fatalf("expected same-build upgrade to succeed, got build=%d err=%v", gotBuild, err)
	}

	// 4. Downgrade 23 -> 22 is rejected.
	if _, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: candBin,
		SigText:          sig22,
		CurrentBuild:     23,
		TargetBinPath:    targetBin,
	}); !errors.Is(err, ErrDowngradeRejected) {
		t.Fatalf("expected ErrDowngradeRejected, got %v", err)
	}

	// 5. Wrong signing key is rejected.
	wrongSig, _, err := SignBinaryFile(candBin, 24, wrongPriv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: candBin,
		SigText:          wrongSig,
		CurrentBuild:     22,
		TargetBinPath:    targetBin,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong key, got %v", err)
	}

	// 6. Tampered binary is rejected.
	tamperedBin := filepath.Join(dir, "tampered-egresscoped")
	if err := os.WriteFile(tamperedBin, []byte("evil-daemon-v22"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: tamperedBin,
		SigText:          sig22,
		CurrentBuild:     21,
		TargetBinPath:    targetBin,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered binary, got %v", err)
	}

	// 7. Symlink candidate is rejected via O_NOFOLLOW.
	linkPath := filepath.Join(dir, "symlink-egresscoped")
	if err := os.Symlink(candBin, linkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: linkPath,
		SigText:          sig22,
		CurrentBuild:     21,
		TargetBinPath:    targetBin,
	}); err == nil {
		t.Fatal("expected symlink candidate to be rejected")
	}

	// 8. Verified rollback (AllowRollback=true) permits signed candBuild >= MinRollbackBuild even when < CurrentBuild.
	sig23, _, err := SignBinaryFile(candBin, 23, priv)
	if err != nil {
		t.Fatal(err)
	}
	if gotBuild, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: candBin,
		SigText:          sig23,
		CurrentBuild:     179890500,
		TargetBinPath:    targetBin,
		AllowRollback:    true,
	}); err != nil || gotBuild != 23 {
		t.Fatalf("expected verified rollback 179890500 -> 23 to succeed, got build=%d err=%v", gotBuild, err)
	}

	// 9. Rollback below MinRollbackBuild (17 < 18) is still rejected.
	sig17, _, err := SignBinaryFile(candBin, MinRollbackBuild-1, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: candBin,
		SigText:          sig17,
		CurrentBuild:     179890500,
		TargetBinPath:    targetBin,
		AllowRollback:    true,
	}); !errors.Is(err, ErrDowngradeRejected) {
		t.Fatalf("expected ErrDowngradeRejected below MinRollbackBuild, got %v", err)
	}

	// 10. Rollback still enforces Ed25519 signature verification on tampered binary.
	if _, err := VerifyAndInstall(VerifyOptions{
		TrustedKeysPath:  trustFile,
		CandidateBinPath: tamperedBin,
		SigText:          sig23,
		CurrentBuild:     179890500,
		TargetBinPath:    targetBin,
		AllowRollback:    true,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered rollback binary, got %v", err)
	}
}
