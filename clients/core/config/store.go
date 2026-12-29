package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// TailscaleConfig holds embedded Mihomo tsnet Tailscale preferences.
type TailscaleConfig struct {
	Enabled           bool     `json:"enabled"`
	Hostname          string   `json:"hostname"`
	AuthKey           string   `json:"authKey,omitempty"`
	AuthKeyConfigured bool     `json:"authKeyConfigured,omitempty"`
	ControlURL        string   `json:"controlUrl,omitempty"`
	ExitNode          string   `json:"exitNode,omitempty"`
	ExitNodeAllowLAN  bool     `json:"exitNodeAllowLan"`
	AcceptRoutes      bool     `json:"acceptRoutes"`
	AcceptDNS         bool     `json:"acceptDns"`
	Ephemeral         bool     `json:"ephemeral"`
	DefaultUpstream   string   `json:"defaultUpstream,omitempty"`
	ExtraRoutes       []string `json:"extraRoutes,omitempty"`
}

// Profile represents a stored subscription or local Clash/Mihomo YAML profile.
type Profile struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	URL               string    `json:"url"`
	Kind              string    `json:"kind,omitempty"`
	SourceHint        string    `json:"sourceHint,omitempty"`
	UpdatedAt         time.Time `json:"updatedAt"`
	NodeCount         int       `json:"nodeCount"`
	Upload            int64     `json:"upload"`
	Download          int64     `json:"download"`
	Total             int64     `json:"total"`
	Expire     int64     `json:"expire"`
	RawFile    string    `json:"rawFile"`
}

// AgentAccessConfig controls AI Agent (CLI / MCP) access permissions and anti-lockout rollback.
type AgentAccessConfig struct {
	Enabled       bool `json:"enabled"`
	AllowHighRisk bool `json:"allowHighRisk"`
	AutoRollback  bool `json:"autoRollback"`
}

// DefaultAgentAccessConfig returns safe default AI Agent guardrails:
// daily read/diagnostics/routing writes enabled, high-risk actions blocked, connectivity rollback enabled.
func DefaultAgentAccessConfig() AgentAccessConfig {
	return AgentAccessConfig{
		Enabled:       true,
		AllowHighRisk: false,
		AutoRollback:  true,
	}
}

// Settings holds persisted daemon and core preferences.
type Settings struct {
	ProxyEnabled      bool              `json:"proxyEnabled"`
	Mode              string            `json:"mode"`
	MixedPort         int               `json:"mixedPort"`
	AllowLAN          bool              `json:"allowLan"`
	SystemProxy       bool              `json:"systemProxy"`
	TUNEnabled        bool              `json:"tunEnabled"`
	TUNStack          string            `json:"tunStack"`
	GatewayMode       bool              `json:"gatewayMode"`
	LogLevel          string            `json:"logLevel"`
	ControllerAddr    string            `json:"controllerAddr"`
	GeoAutoUpdate     bool              `json:"geoAutoUpdate"`
	GeoUpdateInterval int               `json:"geoUpdateInterval"`
	Tailscale         TailscaleConfig   `json:"tailscale"`
	Agent             AgentAccessConfig `json:"agent"`
}

// AppState is persisted to state.json under the daemon data directory.
type AppState struct {
	ActiveProfileID  string          `json:"activeProfileId"`
	ActiveProfileIDs []string        `json:"activeProfileIds,omitempty"`
	Profiles         []Profile       `json:"profiles"`
	Settings         Settings        `json:"settings"`
	Rules            RulesConfig     `json:"rules"`
	Devices          []GatewayDevice `json:"devices,omitempty"`
	ControllerSecret string          `json:"controllerSecret"`
}

// EffectiveActiveProfileIDs returns deduplicated active profile IDs in order,
// falling back to legacy ActiveProfileID when ActiveProfileIDs is empty.
func (st AppState) EffectiveActiveProfileIDs() []string {
	var raw []string
	if len(st.ActiveProfileIDs) > 0 {
		raw = st.ActiveProfileIDs
	} else if trimmed := strings.TrimSpace(st.ActiveProfileID); trimmed != "" {
		raw = []string{trimmed}
	}
	if len(raw) == 0 {
		return []string{}
	}
	var valid map[string]bool
	if len(st.Profiles) > 0 {
		valid = make(map[string]bool, len(st.Profiles))
		for _, p := range st.Profiles {
			valid[p.ID] = true
		}
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		if valid != nil && !valid[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

// IsProfileActive reports whether profile id is currently active in the node pool.
func (st AppState) IsProfileActive(id string) bool {
	target := strings.TrimSpace(id)
	if target == "" {
		return false
	}
	for _, activeID := range st.EffectiveActiveProfileIDs() {
		if activeID == target {
			return true
		}
	}
	return false
}

// ActiveProfiles returns all active Profile entries in EffectiveActiveProfileIDs order.
func (st AppState) ActiveProfiles() []Profile {
	ids := st.EffectiveActiveProfileIDs()
	if len(ids) == 0 || len(st.Profiles) == 0 {
		return []Profile{}
	}
	byID := make(map[string]Profile, len(st.Profiles))
	for _, p := range st.Profiles {
		byID[p.ID] = p
	}
	out := make([]Profile, 0, len(ids))
	for _, id := range ids {
		if p, ok := byID[id]; ok {
			out = append(out, p)
		}
	}
	return out
}

func dedupeProfileIDs(ids []string, valid map[string]bool) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		if valid != nil && !valid[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

// RuntimeInfo is written to runtime.json while egresscoped is listening so the SwiftUI app can connect.
type RuntimeInfo struct {
	PID        int       `json:"pid"`
	IPCAddr    string    `json:"ipcAddr"`
	IPCToken   string    `json:"ipcToken"`
	AgentToken string    `json:"agentToken,omitempty"`
	Mode       string    `json:"mode"`
	Privileged bool      `json:"privileged"`
	StartedAt  time.Time `json:"startedAt"`
}

// Store manages persisted state, profiles, and runtime discovery metadata.
type Store struct {
	mu       sync.RWMutex
	dataDir  string
	ownerUID int
	ownerGID int
	state    AppState
}

// NewStore creates a Store rooted at dataDir. When running as root in service mode,
// ownerUID and ownerGID should be set to the desktop user's uid/gid so shared files remain readable.
func NewStore(dataDir string, ownerUID, ownerGID int) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("dataDir must not be empty")
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve dataDir: %w", err)
	}
	s := &Store{
		dataDir:  absDir,
		ownerUID: ownerUID,
		ownerGID: ownerGID,
	}
	if err := s.EnsureDir(absDir, 0o755); err != nil {
		return nil, err
	}
	if err := s.EnsureDir(s.ProfilesDir(), 0o755); err != nil {
		return nil, err
	}
	if _, err := s.Load(); err != nil {
		return nil, err
	}
	return s, nil
}

// DataDir returns the absolute data directory path.
func (s *Store) DataDir() string {
	return s.dataDir
}

// ProfilesDir returns the directory storing raw profile YAML files.
func (s *Store) ProfilesDir() string {
	return filepath.Join(s.dataDir, "profiles")
}

// StatePath returns the path to state.json.
func (s *Store) StatePath() string {
	return filepath.Join(s.dataDir, "state.json")
}

// RuntimePath returns the path to runtime.json.
func (s *Store) RuntimePath() string {
	return filepath.Join(s.dataDir, "runtime.json")
}

// ProfilePath resolves and validates the path for a profile ID.
func (s *Store) ProfilePath(id string) (string, error) {
	clean := strings.TrimSpace(id)
	if clean == "" || clean == "." || clean == ".." || filepath.Base(clean) != clean || strings.ContainsAny(clean, `/\`) {
		return "", fmt.Errorf("invalid profile id: %q", id)
	}
	return filepath.Join(s.ProfilesDir(), clean+".yaml"), nil
}

// DefaultSettings returns default client settings.
func DefaultSettings() Settings {
	return Settings{
		ProxyEnabled:      false,
		Mode:              "rule",
		MixedPort:         7890,
		AllowLAN:          false,
		SystemProxy:       false,
		TUNEnabled:        false,
		TUNStack:          "mixed",
		LogLevel:          "info",
		ControllerAddr:    "127.0.0.1:9090",
		GeoAutoUpdate:     true,
		GeoUpdateInterval: 24,
		Tailscale: TailscaleConfig{
			AcceptRoutes: true,
			AcceptDNS:    true,
		},
		Agent: DefaultAgentAccessConfig(),
	}
}

// DefaultState returns a fresh initial AppState.
func DefaultState() AppState {
	return AppState{
		Profiles:         []Profile{},
		Settings:         DefaultSettings(),
		Rules:            DefaultRulesConfig(),
		Devices:          []GatewayDevice{},
		ControllerSecret: GenerateRandomHex(16),
	}
}

// GenerateRandomHex returns n random bytes hex-encoded (2*n characters).
func GenerateRandomHex(numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// EnsureDir creates a directory (and parents) and applies ownerUID/ownerGID if running as root.
func (s *Store) EnsureDir(dir string, perm os.FileMode) error {
	if err := os.MkdirAll(dir, perm); err != nil {
		return fmt.Errorf("create dir %s: %w", dir, err)
	}
	s.chownIfNeeded(dir)
	return nil
}

func (s *Store) chownIfNeeded(path string) {
	if os.Geteuid() == 0 && s.ownerUID >= 0 && s.ownerGID >= 0 {
		_ = os.Chown(path, s.ownerUID, s.ownerGID)
	}
}

// WriteFileAtomic writes data to a temporary file in the same directory and renames it into place.
func (s *Store) WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := s.EnsureDir(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	s.chownIfNeeded(tmpName)
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	cleanup = false
	s.chownIfNeeded(path)
	return nil
}

// Load reads state.json from disk, initializing defaults when absent.
func (s *Store) Load() (AppState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.StatePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			st := DefaultState()
			if saveErr := s.saveLocked(st); saveErr != nil {
				return AppState{}, saveErr
			}
			s.state = cloneState(st)
			return cloneState(st), nil
		}
		return AppState{}, fmt.Errorf("read state.json: %w", err)
	}

	st := AppState{Settings: DefaultSettings()}
	if err := json.Unmarshal(raw, &st); err != nil {
		return AppState{}, fmt.Errorf("parse state.json: %w", err)
	}
	var rawEnvelope struct {
		Settings map[string]json.RawMessage `json:"settings"`
	}
	hasProxyEnabledKey := false
	hasAgentKey := false
	if err := json.Unmarshal(raw, &rawEnvelope); err == nil && rawEnvelope.Settings != nil {
		_, hasProxyEnabledKey = rawEnvelope.Settings["proxyEnabled"]
		_, hasAgentKey = rawEnvelope.Settings["agent"]
	}
	changed := normalizeStateDefaults(&st)
	if !hasProxyEnabledKey {
		st.Settings.ProxyEnabled = len(st.EffectiveActiveProfileIDs()) > 0 && (st.Settings.SystemProxy || st.Settings.TUNEnabled)
		changed = true
	}
	if !hasAgentKey {
		st.Settings.Agent = DefaultAgentAccessConfig()
		changed = true
	}
	if changed {
		if saveErr := s.saveLocked(st); saveErr != nil {
			return AppState{}, saveErr
		}
	}
	s.state = cloneState(st)
	return cloneState(st), nil
}

// GetState returns a deep copy of the cached state.
func (s *Store) GetState() AppState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneState(s.state)
}

// Save atomically persists the given state to state.json.
func (s *Store) Save(st AppState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	normalizeStateDefaults(&st)
	if err := s.saveLocked(st); err != nil {
		return err
	}
	s.state = cloneState(st)
	return nil
}

// Update mutates the current state inside a lock and persists it atomically.
func (s *Store) Update(fn func(*AppState) error) (AppState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := cloneState(s.state)
	if err := fn(&next); err != nil {
		return AppState{}, err
	}
	normalizeStateDefaults(&next)
	if err := s.saveLocked(next); err != nil {
		return AppState{}, err
	}
	s.state = cloneState(next)
	return cloneState(next), nil
}

func (s *Store) saveLocked(st AppState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	data = append(data, '\n')
	return s.WriteFileAtomic(s.StatePath(), data, 0o600)
}

// SaveProfileYAML writes the raw subscription YAML for profile id and returns the relative filename.
func (s *Store) SaveProfileYAML(id string, yamlBytes []byte) (string, error) {
	path, err := s.ProfilePath(id)
	if err != nil {
		return "", err
	}
	if err := s.WriteFileAtomic(path, yamlBytes, 0o600); err != nil {
		return "", err
	}
	return filepath.Base(path), nil
}

// ReadProfileYAML reads the raw subscription YAML for the active or given profile id.
func (s *Store) ReadProfileYAML(id string) ([]byte, error) {
	path, err := s.ProfilePath(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read profile %s: %w", id, err)
	}
	return data, nil
}

// DeleteProfileYAML removes a stored profile YAML file if it exists.
func (s *Store) DeleteProfileYAML(id string) error {
	path, err := s.ProfilePath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete profile %s: %w", id, err)
	}
	return nil
}

// WriteRuntime atomically writes runtime.json with mode 0600 and desktop-user ownership.
func (s *Store) WriteRuntime(info RuntimeInfo) error {
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal runtime info: %w", err)
	}
	data = append(data, '\n')
	return s.WriteFileAtomic(s.RuntimePath(), data, 0o600)
}

// RemoveRuntime deletes runtime.json only if its PID matches the current process.
func (s *Store) RemoveRuntime() {
	raw, err := os.ReadFile(s.RuntimePath())
	if err != nil {
		return
	}
	var info RuntimeInfo
	if json.Unmarshal(raw, &info) == nil && info.PID != 0 && info.PID != os.Getpid() {
		return
	}
	_ = os.Remove(s.RuntimePath())
}

// ReadRuntime reads and parses runtime.json from dataDir.
func ReadRuntime(dataDir string) (RuntimeInfo, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, "runtime.json"))
	if err != nil {
		return RuntimeInfo{}, err
	}
	var info RuntimeInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return RuntimeInfo{}, err
	}
	return info, nil
}

func cloneState(st AppState) AppState {
	out := st
	if len(st.ActiveProfileIDs) > 0 {
		out.ActiveProfileIDs = make([]string, len(st.ActiveProfileIDs))
		copy(out.ActiveProfileIDs, st.ActiveProfileIDs)
	}
	out.Profiles = make([]Profile, len(st.Profiles))
	copy(out.Profiles, st.Profiles)
	if len(st.Settings.Tailscale.ExtraRoutes) > 0 {
		out.Settings.Tailscale.ExtraRoutes = make([]string, len(st.Settings.Tailscale.ExtraRoutes))
		copy(out.Settings.Tailscale.ExtraRoutes, st.Settings.Tailscale.ExtraRoutes)
	}
	out.Rules = CloneRulesConfig(st.Rules)
	if len(st.Devices) > 0 {
		out.Devices = make([]GatewayDevice, len(st.Devices))
		copy(out.Devices, st.Devices)
	} else {
		out.Devices = []GatewayDevice{}
	}
	return out
}

// RedactSettings returns a copy of Settings with secret credentials (such as Tailscale AuthKey)
// stripped and replaced with boolean configured indicators.
func RedactSettings(s Settings) Settings {
	out := s
	if len(s.Tailscale.ExtraRoutes) > 0 {
		out.Tailscale.ExtraRoutes = make([]string, len(s.Tailscale.ExtraRoutes))
		copy(out.Tailscale.ExtraRoutes, s.Tailscale.ExtraRoutes)
	}
	out.Tailscale.AuthKeyConfigured = strings.TrimSpace(s.Tailscale.AuthKey) != ""
	out.Tailscale.AuthKey = ""
	return out
}

func normalizeStateDefaults(st *AppState) bool {
	changed := false
	defs := DefaultSettings()
	if st.Profiles == nil {
		st.Profiles = []Profile{}
		changed = true
	}
	if st.Devices == nil {
		st.Devices = []GatewayDevice{}
		changed = true
	}
	for i := range st.Profiles {
		switch st.Profiles[i].Kind {
		case "g94_subscription":
			st.Profiles[i].Kind = "subscription"
			changed = true
		case "g94_local_yaml":
			st.Profiles[i].Kind = "local_yaml"
			changed = true
		}
	}
	var validProfileIDs map[string]bool
	if len(st.Profiles) > 0 {
		validProfileIDs = make(map[string]bool, len(st.Profiles))
		for _, p := range st.Profiles {
			validProfileIDs[p.ID] = true
		}
	}
	if len(st.ActiveProfileIDs) == 0 && strings.TrimSpace(st.ActiveProfileID) != "" {
		st.ActiveProfileIDs = []string{strings.TrimSpace(st.ActiveProfileID)}
		changed = true
	}
	if len(st.ActiveProfileIDs) > 0 {
		cleaned := dedupeProfileIDs(st.ActiveProfileIDs, validProfileIDs)
		if len(cleaned) != len(st.ActiveProfileIDs) {
			st.ActiveProfileIDs = cleaned
			changed = true
		} else {
			for i := range cleaned {
				if cleaned[i] != st.ActiveProfileIDs[i] {
					st.ActiveProfileIDs = cleaned
					changed = true
					break
				}
			}
		}
	}
	if len(st.ActiveProfileIDs) > 0 {
		if st.ActiveProfileID != st.ActiveProfileIDs[0] {
			st.ActiveProfileID = st.ActiveProfileIDs[0]
			changed = true
		}
	} else if len(st.Profiles) > 0 && st.ActiveProfileID != "" {
		st.ActiveProfileID = ""
		changed = true
	}
	if st.Settings.Mode == "" {
		st.Settings.Mode = defs.Mode
		changed = true
	}
	if st.Settings.MixedPort <= 0 || st.Settings.MixedPort > 65535 {
		st.Settings.MixedPort = defs.MixedPort
		changed = true
	}
	if st.Settings.TUNStack == "" {
		st.Settings.TUNStack = defs.TUNStack
		changed = true
	}
	if st.Settings.LogLevel == "" {
		st.Settings.LogLevel = defs.LogLevel
		changed = true
	}
	if st.Settings.ControllerAddr == "" {
		st.Settings.ControllerAddr = defs.ControllerAddr
		changed = true
	}
	if st.Settings.GeoUpdateInterval <= 0 || st.Settings.GeoUpdateInterval > 720 {
		st.Settings.GeoUpdateInterval = defs.GeoUpdateInterval
		changed = true
	}
	if !st.Rules.Initialized {
		st.Rules.Initialized = true
		st.Rules.CatalogVersion = CurrentRuleCatalogVersion
		st.Rules.RuleSets = DefaultRuleSets()
		if st.Rules.CustomRules == nil {
			st.Rules.CustomRules = []CustomRule{}
		}
		changed = true
	} else {
		if st.Rules.CustomRules == nil {
			st.Rules.CustomRules = []CustomRule{}
			changed = true
		}
		if st.Rules.RuleSets == nil {
			st.Rules.RuleSets = []RuleSet{}
			changed = true
		}
		if st.Rules.CatalogVersion < CurrentRuleCatalogVersion {
			if IsUnmodifiedManagedRuleSets(st.Rules.RuleSets) {
				st.Rules.RuleSets = DefaultRuleSets()
			}
			st.Rules.CatalogVersion = CurrentRuleCatalogVersion
			changed = true
		}
	}
	if st.ControllerSecret == "" {
		st.ControllerSecret = GenerateRandomHex(16)
		changed = true
	}
	return changed
}
