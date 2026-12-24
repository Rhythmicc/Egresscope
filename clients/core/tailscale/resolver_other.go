//go:build !darwin

package tailscale

// DefaultResolverDir is unused outside macOS.
const DefaultResolverDir = ""

// ResolverManager is a no-op stub on non-macOS platforms.
type ResolverManager struct{}

// NewResolverManager returns a no-op ResolverManager on non-macOS platforms.
func NewResolverManager(_ string, _ func(source, level, msg string)) *ResolverManager {
	return &ResolverManager{}
}

// Sync is a no-op on non-macOS platforms.
func (rm *ResolverManager) Sync(_ bool, _ int, _ []string) error {
	return nil
}

// Cleanup is a no-op on non-macOS platforms.
func (rm *ResolverManager) Cleanup() error {
	return nil
}
