//go:build darwin

package tailscale

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

const (
	// DefaultResolverDir is macOS's per-domain DNS resolver directory.
	DefaultResolverDir = "/etc/resolver"
	resolverMarker     = "# Managed by Egresscope (Tailscale MagicDNS)"
)

var validResolverDomainRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

// ResolverManager maintains macOS /etc/resolver/<domain> files pointing MagicDNS domains
// to Egresscope's local tsnet DNS forwarder while never touching user-managed files.
type ResolverManager struct {
	mu      sync.Mutex
	dir     string
	managed map[string]bool
	logFn   func(source, level, msg string)
}

// NewResolverManager creates a ResolverManager rooted at dir (defaults to /etc/resolver).
func NewResolverManager(dir string, logFn func(source, level, msg string)) *ResolverManager {
	target := strings.TrimSpace(dir)
	if target == "" {
		target = DefaultResolverDir
	}
	return &ResolverManager{
		dir:     target,
		managed: make(map[string]bool),
		logFn:   logFn,
	}
}

func sanitizeResolverDomain(raw string) string {
	d := strings.ToLower(strings.Trim(strings.TrimSpace(raw), "."))
	if d == "" || len(d) > 253 || strings.Contains(d, "..") || strings.ContainsAny(d, `/\`) {
		return ""
	}
	if !validResolverDomainRe.MatchString(d) {
		return ""
	}
	return d
}

func isEgresscopeManagedFile(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	firstLine, _, _ := bytes.Cut(data, []byte("\n"))
	return strings.HasPrefix(strings.TrimSpace(string(firstLine)), "# Managed by Egresscope")
}

// Sync atomically reconciles Egresscope-managed resolver files with the desired domain list.
// When disabled or dnsPort <= 0 or domains is empty, all Egresscope-managed files are removed.
func (rm *ResolverManager) Sync(enabled bool, dnsPort int, domains []string) error {
	if rm == nil {
		return nil
	}
	if !enabled || dnsPort <= 0 || dnsPort > 65535 {
		return rm.Cleanup()
	}

	seen := make(map[string]bool, len(domains))
	desired := make([]string, 0, len(domains))
	for _, raw := range domains {
		d := sanitizeResolverDomain(raw)
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		desired = append(desired, d)
	}
	sort.Strings(desired)
	if len(desired) == 0 {
		return rm.Cleanup()
	}

	rm.mu.Lock()
	defer rm.mu.Unlock()

	if err := os.MkdirAll(rm.dir, 0o755); err != nil {
		return fmt.Errorf("create resolver dir %s: %w", rm.dir, err)
	}

	content := fmt.Sprintf("%s\nnameserver 127.0.0.1\nport %d\n", resolverMarker, dnsPort)
	contentBytes := []byte(content)

	desiredSet := make(map[string]bool, len(desired))
	for _, domain := range desired {
		desiredSet[domain] = true
		targetPath := filepath.Join(rm.dir, domain)
		if existing, err := os.ReadFile(targetPath); err == nil {
			if !isEgresscopeManagedFile(targetPath) {
				// Never overwrite a user- or system-managed resolver file (e.g. official Tailscale).
				if rm.logFn != nil {
					rm.logFn("tailscale", "warning", fmt.Sprintf("skipping non-Egresscope resolver file: %s", targetPath))
				}
				continue
			}
			if bytes.Equal(existing, contentBytes) {
				rm.managed[domain] = true
				continue
			}
		}
		tmp, err := os.CreateTemp(rm.dir, ".egresscope-resolver-*")
		if err != nil {
			return fmt.Errorf("create temp resolver for %s: %w", domain, err)
		}
		tmpName := tmp.Name()
		if err := tmp.Chmod(0o644); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if _, err := tmp.Write(contentBytes); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
		if err := os.Rename(tmpName, targetPath); err != nil {
			_ = os.Remove(tmpName)
			return fmt.Errorf("install resolver file %s: %w", targetPath, err)
		}
		rm.managed[domain] = true
	}

	// Remove any stale Egresscope-managed resolver files (including leftovers from a prior daemon run).
	rm.removeStaleLocked(desiredSet)
	return nil
}

// Cleanup deletes all Egresscope-managed files inside the resolver directory.
func (rm *ResolverManager) Cleanup() error {
	if rm == nil {
		return nil
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.removeStaleLocked(nil)
	return nil
}

func (rm *ResolverManager) removeStaleLocked(keep map[string]bool) {
	entries, err := os.ReadDir(rm.dir)
	if err != nil {
		rm.managed = make(map[string]bool)
		return
	}
	nextManaged := make(map[string]bool, len(keep))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if keep != nil && keep[name] {
			if rm.managed[name] {
				nextManaged[name] = true
			}
			continue
		}
		fullPath := filepath.Join(rm.dir, name)
		if isEgresscopeManagedFile(fullPath) {
			_ = os.Remove(fullPath)
		}
	}
	rm.managed = nextManaged
}
