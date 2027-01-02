package authorize

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	// SignaturePrefix versions the signed daemon payload format.
	SignaturePrefix = "v1"
	domainSeparator = "egresscope-daemon/darwin/v1"
	// MinRollbackBuild is the lowest signed build number accepted during verified rollback or channel switch.
	MinRollbackBuild = 18
	maxBinaryBytes   = 256 << 20
	maxGeoIPBytes    = 64 << 20
)

var (
	// ErrTrustNotEnrolled is returned when no root-owned trusted_keys.pub exists yet.
	ErrTrustNotEnrolled = errors.New("trusted_keys.pub not enrolled")
	// ErrDowngradeRejected is returned when a signed binary has a build number lower than CurrentBuild.
	ErrDowngradeRejected = errors.New("signed daemon build number is older than running build")
	// ErrInvalidSignature is returned when Ed25519 verification fails against all trusted keys.
	ErrInvalidSignature = errors.New("invalid Ed25519 signature for daemon binary")
)

// VerifyOptions configures atomic verification and replacement for a privileged daemon self-upgrade.
type VerifyOptions struct {
	TrustedKeysPath    string
	CandidateBinPath   string
	SigText            string
	CurrentBuild       int
	TargetBinPath      string
	CandidateGeoIPPath string
	TargetGeoIPPath    string
	ValidateGeoIPFn    func([]byte) error
	RequireRoot        bool
	AllowRollback      bool
}

// ParseDaemonBuildNumber extracts the trailing positive build integer from "<version>-<build>".
// Returns 0 for "dev" or unparseable strings.
func ParseDaemonBuildNumber(daemonVersion string) int {
	trimmed := strings.TrimSpace(daemonVersion)
	if trimmed == "" || trimmed == "dev" {
		return 0
	}
	idx := strings.LastIndexByte(trimmed, '-')
	if idx < 0 || idx+1 >= len(trimmed) {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(trimmed[idx+1:]))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func signingMessage(buildNumber int, sha256Hex string) []byte {
	return []byte(domainSeparator + "\n" + strconv.Itoa(buildNumber) + "\n" + strings.ToLower(sha256Hex) + "\n")
}

// ParseSignature parses "v1:<buildNumber>:<hexEd25519Sig>".
func ParseSignature(sigText string) (buildNumber int, sig []byte, err error) {
	trimmed := strings.TrimSpace(sigText)
	parts := strings.Split(trimmed, ":")
	if len(parts) != 3 || parts[0] != SignaturePrefix {
		return 0, nil, errors.New("invalid signature format (expected v1:<build>:<hex>)")
	}
	buildNumber, err = strconv.Atoi(parts[1])
	if err != nil || buildNumber <= 0 {
		return 0, nil, errors.New("invalid build number in signature")
	}
	sig, err = hex.DecodeString(strings.TrimSpace(parts[2]))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return 0, nil, errors.New("invalid Ed25519 signature bytes")
	}
	return buildNumber, sig, nil
}

// GenerateOrLoadSigningKey loads an Ed25519 signing key from EGRESSCOPE_SIGNING_KEY (hex seed or full key),
// or loads/generates a persistent 0600 key file at path.
func GenerateOrLoadSigningKey(path string) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	if envHex := strings.TrimSpace(os.Getenv("EGRESSCOPE_SIGNING_KEY")); envHex != "" {
		return parsePrivateKeyHex(envHex)
	}
	if strings.TrimSpace(path) == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, nil, err
		}
		path = filepath.Join(home, ".config", "egresscope", "release-signing.key")
	}
	if raw, err := os.ReadFile(path); err == nil {
		return parsePrivateKeyHex(strings.TrimSpace(string(raw)))
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	seedHex := hex.EncodeToString(priv.Seed()) + "\n"
	if err := os.WriteFile(path, []byte(seedHex), 0o600); err != nil {
		return nil, nil, err
	}
	return priv, pub, nil
}

func parsePrivateKeyHex(raw string) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	decoded, err := hex.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("invalid hex signing key: %w", err)
	}
	switch len(decoded) {
	case ed25519.SeedSize:
		priv := ed25519.NewKeyFromSeed(decoded)
		return priv, priv.Public().(ed25519.PublicKey), nil
	case ed25519.PrivateKeySize:
		priv := ed25519.PrivateKey(decoded)
		return priv, priv.Public().(ed25519.PublicKey), nil
	default:
		return nil, nil, fmt.Errorf("unexpected signing key length %d (expected %d or %d bytes)", len(decoded), ed25519.SeedSize, ed25519.PrivateKeySize)
	}
}

// ParseTrustedKeys parses newline-delimited hex-encoded Ed25519 public keys (ignoring blanks and '#' comments).
func ParseTrustedKeys(raw []byte) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		decoded, err := hex.DecodeString(trimmed)
		if err != nil || len(decoded) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("invalid trusted public key entry")
		}
		keys = append(keys, ed25519.PublicKey(decoded))
	}
	if len(keys) == 0 {
		return nil, errors.New("no valid trusted public keys found")
	}
	return keys, nil
}

// SignBinaryFile computes the SHA-256 digest of binPath and returns the formatted signature and public key hex.
func SignBinaryFile(binPath string, buildNumber int, priv ed25519.PrivateKey) (sigText string, pubHex string, err error) {
	if buildNumber <= 0 {
		return "", "", errors.New("build number must be positive")
	}
	data, err := readRegularNoFollow(binPath, maxBinaryBytes, false)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])
	sig := ed25519.Sign(priv, signingMessage(buildNumber, sumHex))
	pub := priv.Public().(ed25519.PublicKey)
	return fmt.Sprintf("%s:%d:%s\n", SignaturePrefix, buildNumber, hex.EncodeToString(sig)), hex.EncodeToString(pub) + "\n", nil
}

// VerifyBinaryFile checks sigText against trustedKeysBytes without modifying any files on disk.
func VerifyBinaryFile(binPath, sigText string, trustedKeysBytes []byte) (int, error) {
	keys, err := ParseTrustedKeys(trustedKeysBytes)
	if err != nil {
		return 0, err
	}
	buildNumber, sig, err := ParseSignature(sigText)
	if err != nil {
		return 0, err
	}
	data, err := readRegularNoFollow(binPath, maxBinaryBytes, false)
	if err != nil {
		return 0, err
	}
	sum := sha256.Sum256(data)
	msg := signingMessage(buildNumber, hex.EncodeToString(sum[:]))
	for _, pub := range keys {
		if ed25519.Verify(pub, msg, sig) {
			return buildNumber, nil
		}
	}
	return 0, ErrInvalidSignature
}

// VerifyAndInstall validates trusted_keys.pub, verifies the candidate binary via O_NOFOLLOW with zero TOCTOU,
// enforces monotonic build number (newBuild >= CurrentBuild), and atomically installs binary (+ optional geoip).
func VerifyAndInstall(opts VerifyOptions) (int, error) {
	if opts.RequireRoot && os.Geteuid() != 0 {
		return 0, errors.New("self-upgrade requires root privileges")
	}
	if strings.TrimSpace(opts.TrustedKeysPath) == "" || strings.TrimSpace(opts.CandidateBinPath) == "" || strings.TrimSpace(opts.TargetBinPath) == "" {
		return 0, errors.New("missing required upgrade paths")
	}

	trustedBytes, err := readRegularNoFollow(opts.TrustedKeysPath, 64*1024, opts.RequireRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, ErrTrustNotEnrolled
		}
		return 0, fmt.Errorf("read trusted keys: %w", err)
	}
	keys, err := ParseTrustedKeys(trustedBytes)
	if err != nil {
		return 0, fmt.Errorf("parse trusted keys: %w", err)
	}

	candBuild, sig, err := ParseSignature(opts.SigText)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalidSignature, err)
	}
	if opts.AllowRollback {
		if candBuild < MinRollbackBuild {
			return 0, fmt.Errorf("%w: candidate=%d below minimum=%d", ErrDowngradeRejected, candBuild, MinRollbackBuild)
		}
	} else if opts.CurrentBuild > 0 && candBuild < opts.CurrentBuild {
		return 0, fmt.Errorf("%w: candidate=%d current=%d", ErrDowngradeRejected, candBuild, opts.CurrentBuild)
	}

	binBytes, err := readRegularNoFollow(opts.CandidateBinPath, maxBinaryBytes, false)
	if err != nil {
		return 0, fmt.Errorf("read candidate binary: %w", err)
	}
	sum := sha256.Sum256(binBytes)
	msg := signingMessage(candBuild, hex.EncodeToString(sum[:]))

	verified := false
	for _, pub := range keys {
		if ed25519.Verify(pub, msg, sig) {
			verified = true
			break
		}
	}
	if !verified {
		return 0, ErrInvalidSignature
	}

	if err := writeAtomic(opts.TargetBinPath, binBytes, 0o755, opts.RequireRoot); err != nil {
		return 0, fmt.Errorf("install verified daemon binary: %w", err)
	}

	if strings.TrimSpace(opts.CandidateGeoIPPath) != "" && strings.TrimSpace(opts.TargetGeoIPPath) != "" {
		if geoBytes, gerr := readRegularNoFollow(opts.CandidateGeoIPPath, maxGeoIPBytes, false); gerr == nil && len(geoBytes) > 0 {
			if opts.ValidateGeoIPFn == nil || opts.ValidateGeoIPFn(geoBytes) == nil {
				_ = writeAtomic(opts.TargetGeoIPPath, geoBytes, 0o644, opts.RequireRoot)
			}
		}
	}

	return candBuild, nil
}

func readRegularNoFollow(path string, maxBytes int64, requireRootOwned bool) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if requireRootOwned {
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 {
			return nil, fmt.Errorf("%s must be owned by root", path)
		}
		if info.Mode().Perm()&0o022 != 0 {
			return nil, fmt.Errorf("%s must not be group/world writable", path)
		}
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%s exceeds size limit (%d bytes)", path, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s exceeds size limit (%d bytes)", path, maxBytes)
	}
	return data, nil
}

func writeAtomic(targetPath string, data []byte, perm os.FileMode, chownRoot bool) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".egresscope-upgrade-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if chownRoot {
		if err := tmp.Chown(0, 0); err != nil {
			cleanup()
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, targetPath)
}
