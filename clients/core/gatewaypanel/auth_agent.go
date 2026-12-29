package gatewaypanel

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/pbkdf2"
)

const (
	pbkdf2Iterations   = 420000
	sessionCookieName  = "egresscope_session"
	legacyCookieName   = "ssslab_session"
	sessionTTLSeconds  = 12 * 3600
	agentSettingsKey   = "agent_access"
	agentTokenPrefix   = "ega_"
)

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{3,64}$`)

// User represents an authenticated Web UI user or AI Agent principal.
type User struct {
	ID             int64    `json:"id"`
	Username       string   `json:"username"`
	Role           string   `json:"role"`
	AllowedDevices []string `json:"allowedDevices"`
	IsAgent        bool     `json:"isAgent,omitempty"`
	AllowHighRisk  bool     `json:"allowHighRisk,omitempty"`
	AutoRollback   bool     `json:"autoRollback,omitempty"`
}

// HashPassword produces an exact Python-compatible PBKDF2-SHA256 password hash:
// pbkdf2_sha256$420000$<urlsafe_b64_padded_salt>$<urlsafe_b64_padded_digest>
func HashPassword(password string, salt []byte) string {
	if len(salt) == 0 {
		salt = make([]byte, 16)
		_, _ = rand.Read(salt)
	}
	digest := pbkdf2.Key([]byte(password), salt, pbkdf2Iterations, 32, sha256.New)
	// Python's base64.urlsafe_b64encode keeps '=' padding, matching base64.URLEncoding.
	return fmt.Sprintf(
		"pbkdf2_sha256$%d$%s$%s",
		pbkdf2Iterations,
		base64.URLEncoding.EncodeToString(salt),
		base64.URLEncoding.EncodeToString(digest),
	)
}

// VerifyPassword verifies a password against a Python or Go PBKDF2-SHA256 hash.
func VerifyPassword(password, encoded string) bool {
	parts := strings.SplitN(encoded, "$", 4)
	if len(parts) != 4 {
		return false
	}
	rounds, err := strconv.Atoi(parts[1])
	if err != nil || rounds <= 0 {
		return false
	}
	salt, err := decodeBase64URLFlexible(parts[2])
	if err != nil {
		return false
	}
	digest := pbkdf2.Key([]byte(password), salt, rounds, 32, sha256.New)
	actual := base64.URLEncoding.EncodeToString(digest)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(parts[3])) == 1
}

func decodeBase64URLFlexible(s string) ([]byte, error) {
	if rem := len(s) % 4; rem != 0 {
		s += strings.Repeat("=", 4-rem)
	}
	return base64.URLEncoding.DecodeString(s)
}

// AuthStore manages users and HMAC session cookies compatible with Python auth.py.
type AuthStore struct {
	settings Settings
	db       *DB
}

func NewAuthStore(settings Settings, db *DB) *AuthStore {
	return &AuthStore{settings: settings, db: db}
}

// Initialize validates secrets, runs schema migrations, and seeds the initial admin user if empty.
// Heavy daily rollup backfills are launched asynchronously by Server.Start to avoid delaying boot on multi-GB DBs.
func (a *AuthStore) Initialize() error {
	if len(a.settings.SessionSecret) < 32 {
		return errors.New("EGRESSCOPE_SESSION_SECRET is required and must contain at least 32 characters")
	}
	if err := a.db.Migrate(); err != nil {
		return err
	}
	var count int
	if err := a.db.SQL.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		if a.settings.AdminPassword == "" {
			return errors.New("EGRESSCOPE_ADMIN_PASSWORD is required for the initial administrator")
		}
		_, err := a.db.SQL.Exec(
			"INSERT INTO users(username,password_hash,role,allowed_devices,created_at) VALUES(?,?,?,?,?)",
			a.settings.AdminUsername,
			HashPassword(a.settings.AdminPassword, nil),
			"admin",
			"[]",
			time.Now().Unix(),
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func parseAllowedDevicesJSON(raw string) []string {
	out := make([]string, 0)
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = make([]string, 0)
	}
	return out
}

func normalizeAllowedDevices(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

func (a *AuthStore) Authenticate(username, password string) *User {
	var u User
	var hash, allowedRaw string
	err := a.db.SQL.QueryRow(
		"SELECT id, username, password_hash, role, allowed_devices FROM users WHERE username = ?",
		username,
	).Scan(&u.ID, &u.Username, &hash, &u.Role, &allowedRaw)
	if err != nil || !VerifyPassword(password, hash) {
		return nil
	}
	u.AllowedDevices = parseAllowedDevicesJSON(allowedRaw)
	return &u
}

func (a *AuthStore) ListUsers() ([]User, error) {
	rows, err := a.db.SQL.Query("SELECT id, username, role, allowed_devices FROM users ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := make([]User, 0)
	for rows.Next() {
		var u User
		var allowedRaw string
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &allowedRaw); err != nil {
			return nil, err
		}
		u.AllowedDevices = parseAllowedDevicesJSON(allowedRaw)
		users = append(users, u)
	}
	return users, rows.Err()
}

func (a *AuthStore) CreateUser(username, password, role string, allowedDevices []string) (User, error) {
	username = strings.TrimSpace(username)
	if !usernameRe.MatchString(username) {
		return User{}, errors.New("用户名只能包含字母、数字、点、下划线和连字符，长度 3–64 位")
	}
	if len(password) < 12 {
		return User{}, errors.New("密码至少需要 12 个字符")
	}
	if role != "admin" && role != "viewer" {
		return User{}, errors.New("角色必须是 admin 或 viewer")
	}
	allowed := normalizeAllowedDevices(allowedDevices)
	allowedJSON, _ := json.Marshal(allowed)
	res, err := a.db.SQL.Exec(
		"INSERT INTO users(username,password_hash,role,allowed_devices,created_at) VALUES(?,?,?,?,?)",
		username, HashPassword(password, nil), role, string(allowedJSON), time.Now().Unix(),
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "constraint") {
			return User{}, errors.New("用户名已存在")
		}
		return User{}, err
	}
	id, _ := res.LastInsertId()
	return User{ID: id, Username: username, Role: role, AllowedDevices: allowed}, nil
}

func (a *AuthStore) UpdateUser(userID int64, role *string, allowedDevices *[]string, password *string) (User, error) {
	updates := make([]string, 0, 4)
	args := make([]any, 0, 5)
	if role != nil {
		if *role != "admin" && *role != "viewer" {
			return User{}, errors.New("角色必须是 admin 或 viewer")
		}
		updates = append(updates, "role = ?")
		args = append(args, *role)
	}
	if allowedDevices != nil {
		allowed := normalizeAllowedDevices(*allowedDevices)
		allowedJSON, _ := json.Marshal(allowed)
		updates = append(updates, "allowed_devices = ?")
		args = append(args, string(allowedJSON))
	}
	if password != nil {
		if len(*password) < 12 {
			return User{}, errors.New("密码至少需要 12 个字符")
		}
		updates = append(updates, "password_hash = ?", "session_version = session_version + 1")
		args = append(args, HashPassword(*password, nil))
	}
	if len(updates) == 0 {
		return User{}, errors.New("没有需要更新的字段")
	}
	args = append(args, userID)
	res, err := a.db.SQL.Exec("UPDATE users SET "+strings.Join(updates, ", ")+" WHERE id = ?", args...)
	if err != nil {
		return User{}, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return User{}, errors.New("用户不存在")
	}
	return a.getUserByID(userID)
}

func (a *AuthStore) ChangePassword(userID int64, currentPassword, newPassword string) (User, error) {
	if len(newPassword) < 12 {
		return User{}, errors.New("新密码至少需要 12 个字符")
	}
	var hash string
	if err := a.db.SQL.QueryRow("SELECT password_hash FROM users WHERE id = ?", userID).Scan(&hash); err != nil {
		return User{}, errors.New("当前密码不正确")
	}
	if !VerifyPassword(currentPassword, hash) {
		return User{}, errors.New("当前密码不正确")
	}
	if VerifyPassword(newPassword, hash) {
		return User{}, errors.New("新密码不能与当前密码相同")
	}
	if _, err := a.db.SQL.Exec(
		"UPDATE users SET password_hash = ?, session_version = session_version + 1 WHERE id = ?",
		HashPassword(newPassword, nil), userID,
	); err != nil {
		return User{}, err
	}
	return a.getUserByID(userID)
}

func (a *AuthStore) getUserByID(userID int64) (User, error) {
	var u User
	var allowedRaw string
	err := a.db.SQL.QueryRow(
		"SELECT id, username, role, allowed_devices FROM users WHERE id = ?",
		userID,
	).Scan(&u.ID, &u.Username, &u.Role, &allowedRaw)
	if err != nil {
		return User{}, err
	}
	u.AllowedDevices = parseAllowedDevicesJSON(allowedRaw)
	return u, nil
}

type sessionTokenPayload struct {
	Sub int64 `json:"sub"`
	Ver int   `json:"ver"`
	Exp int64 `json:"exp"`
}

// Token mints an exact Python-compatible HMAC-SHA256 session cookie token (RawURLEncoding, no '=' padding).
func (a *AuthStore) Token(user User) (string, error) {
	var ver int
	if err := a.db.SQL.QueryRow("SELECT session_version FROM users WHERE id = ?", user.ID).Scan(&ver); err != nil {
		return "", errors.New("user no longer exists")
	}
	payloadBytes, err := json.Marshal(sessionTokenPayload{
		Sub: user.ID,
		Ver: ver,
		Exp: time.Now().Unix() + sessionTTLSeconds,
	})
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, []byte(a.settings.SessionSecret))
	_, _ = mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig, nil
}

// Verify validates a session cookie token signed by either Python auth.py or Go AuthStore.
func (a *AuthStore) Verify(token string) *User {
	if token == "" {
		return nil
	}
	encoded, sig, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || sig == "" {
		return nil
	}
	mac := hmac.New(sha256.New, []byte(a.settings.SessionSecret))
	_, _ = mac.Write([]byte(encoded))
	expected := mac.Sum(nil)
	actual, err := decodeBase64URLFlexible(sig)
	if err != nil || !hmac.Equal(expected, actual) {
		return nil
	}
	payloadBytes, err := decodeBase64URLFlexible(encoded)
	if err != nil {
		return nil
	}
	var payload sessionTokenPayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		return nil
	}
	if payload.Exp < time.Now().Unix() {
		return nil
	}
	var u User
	var allowedRaw string
	var sessionVersion int
	if err := a.db.SQL.QueryRow(
		"SELECT id, username, role, allowed_devices, session_version FROM users WHERE id = ?",
		payload.Sub,
	).Scan(&u.ID, &u.Username, &u.Role, &allowedRaw, &sessionVersion); err != nil {
		return nil
	}
	if payload.Ver != sessionVersion {
		return nil
	}
	u.AllowedDevices = parseAllowedDevicesJSON(allowedRaw)
	return &u
}

// LoginRateLimiter limits brute-force login/password attempts in-process.
type LoginRateLimiter struct {
	mu            sync.Mutex
	attempts      int
	windowSeconds float64
	failures      map[string][]time.Time
}

func NewLoginRateLimiter(attempts int, windowSeconds int) *LoginRateLimiter {
	return &LoginRateLimiter{
		attempts:      attempts,
		windowSeconds: float64(windowSeconds),
		failures:      make(map[string][]time.Time),
	}
}

func (l *LoginRateLimiter) Check(key string) int {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	list := l.failures[key]
	cutoff := now.Add(-time.Duration(l.windowSeconds) * time.Second)
	kept := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(l.failures, key)
		return 0
	}
	l.failures[key] = kept
	if len(kept) < l.attempts {
		return 0
	}
	rem := int(l.windowSeconds - now.Sub(kept[0]).Seconds() + 0.5)
	if rem < 1 {
		rem = 1
	}
	return rem
}

func (l *LoginRateLimiter) Failure(key string) {
	l.mu.Lock()
	l.failures[key] = append(l.failures[key], time.Now())
	l.mu.Unlock()
}

func (l *LoginRateLimiter) Success(key string) {
	l.mu.Lock()
	delete(l.failures, key)
	l.mu.Unlock()
}

// --- AI Agent Access Store & Guardrails (parity with agent_access.py) ---

type AgentAuthError struct {
	StatusCode int
	Code       string
	Detail     string
}

func (e *AgentAuthError) Error() string {
	return e.Detail
}

type agentAccessRecord struct {
	Enabled       bool   `json:"enabled"`
	AllowHighRisk bool   `json:"allowHighRisk"`
	AutoRollback  bool   `json:"autoRollback"`
	TokenHash     string `json:"tokenHash"`
	TokenPrefix   string `json:"tokenPrefix"`
	CreatedAt     *int64 `json:"createdAt"`
	LastUsedAt    *int64 `json:"lastUsedAt"`
}

type AgentAccessStore struct {
	db          *DB
	mu          sync.Mutex
	lastTouchAt time.Time
}

func NewAgentAccessStore(db *DB) *AgentAccessStore {
	return &AgentAccessStore{db: db}
}

func defaultAgentAccessRecord() agentAccessRecord {
	return agentAccessRecord{
		Enabled:       true,
		AllowHighRisk: false,
		AutoRollback:  true,
	}
}

func (s *AgentAccessStore) loadRaw() agentAccessRecord {
	base := defaultAgentAccessRecord()
	var val string
	err := s.db.SQL.QueryRow("SELECT value FROM app_settings WHERE key = ?", agentSettingsKey).Scan(&val)
	if err != nil {
		return base
	}
	var parsed agentAccessRecord
	if err := json.Unmarshal([]byte(val), &parsed); err != nil {
		return base
	}
	// Preserve default true for missing fields if partial JSON was stored.
	var rawMap map[string]any
	if json.Unmarshal([]byte(val), &rawMap) == nil {
		if _, ok := rawMap["enabled"]; !ok {
			parsed.Enabled = true
		}
		if _, ok := rawMap["autoRollback"]; !ok {
			parsed.AutoRollback = true
		}
	}
	return parsed
}

func (s *AgentAccessStore) saveRaw(rec agentAccessRecord) error {
	encoded, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = s.db.SQL.Exec(
		`INSERT INTO app_settings(key, value, updated_at) VALUES(?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		agentSettingsKey, string(encoded), time.Now().Unix(),
	)
	return err
}

func toPublicAgentAccess(rec agentAccessRecord) map[string]any {
	configured := rec.TokenHash != ""
	var prefix string
	var createdAt any
	var lastUsedAt any
	if configured {
		prefix = rec.TokenPrefix
		if rec.CreatedAt != nil {
			createdAt = *rec.CreatedAt
		}
		if rec.LastUsedAt != nil {
			lastUsedAt = *rec.LastUsedAt
		}
	}
	return map[string]any{
		"enabled":         rec.Enabled,
		"allowHighRisk":   rec.AllowHighRisk,
		"autoRollback":    rec.AutoRollback,
		"tokenConfigured": configured,
		"tokenPrefix":     prefix,
		"createdAt":       createdAt,
		"lastUsedAt":      lastUsedAt,
	}
}

func (s *AgentAccessStore) GetPublic() map[string]any {
	return toPublicAgentAccess(s.loadRaw())
}

func (s *AgentAccessStore) UpdatePolicy(enabled, allowHighRisk, autoRollback *bool) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.loadRaw()
	if enabled != nil {
		rec.Enabled = *enabled
	}
	if allowHighRisk != nil {
		rec.AllowHighRisk = *allowHighRisk
	}
	if autoRollback != nil {
		rec.AutoRollback = *autoRollback
	}
	if err := s.saveRaw(rec); err != nil {
		return nil, err
	}
	return toPublicAgentAccess(rec), nil
}

func (s *AgentAccessStore) RotateToken() (string, map[string]any, error) {
	rawBytes := make([]byte, 24)
	_, _ = rand.Read(rawBytes)
	rawToken := agentTokenPrefix + hex.EncodeToString(rawBytes)
	sum := sha256.Sum256([]byte(rawToken))
	digest := hex.EncodeToString(sum[:])
	now := time.Now().Unix()

	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.loadRaw()
	rec.TokenHash = digest
	rec.TokenPrefix = rawToken[:12] + "••••"
	rec.CreatedAt = &now
	rec.LastUsedAt = nil
	if err := s.saveRaw(rec); err != nil {
		return "", nil, err
	}
	return rawToken, toPublicAgentAccess(rec), nil
}

func (s *AgentAccessStore) RevokeToken() (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.loadRaw()
	rec.TokenHash = ""
	rec.TokenPrefix = ""
	rec.CreatedAt = nil
	rec.LastUsedAt = nil
	if err := s.saveRaw(rec); err != nil {
		return nil, err
	}
	return toPublicAgentAccess(rec), nil
}

func (s *AgentAccessStore) VerifyBearer(rawToken string) (*User, *AgentAuthError) {
	cleaned := strings.TrimSpace(rawToken)
	if !strings.HasPrefix(cleaned, agentTokenPrefix) {
		return nil, &AgentAuthError{StatusCode: http.StatusUnauthorized, Code: "invalid_agent_token", Detail: "AI Agent 令牌格式无效"}
	}
	sum := sha256.Sum256([]byte(cleaned))
	digest := hex.EncodeToString(sum[:])

	rec := s.loadRaw()
	if rec.TokenHash == "" || subtle.ConstantTimeCompare([]byte(rec.TokenHash), []byte(digest)) != 1 {
		return nil, &AgentAuthError{StatusCode: http.StatusUnauthorized, Code: "invalid_agent_token", Detail: "AI Agent 令牌无效或已吊销"}
	}
	if !rec.Enabled {
		return nil, &AgentAuthError{
			StatusCode: http.StatusForbidden,
			Code:       "agent_disabled",
			Detail:     "AI Agent 接入已在网关设置中关闭；请在「网关设置 -> AI Agent」中开启",
		}
	}

	var adminID int64 = 1
	_ = s.db.SQL.QueryRow("SELECT id FROM users WHERE role = 'admin' ORDER BY id LIMIT 1").Scan(&adminID)

	s.mu.Lock()
	if time.Since(s.lastTouchAt) >= 60*time.Second {
		s.lastTouchAt = time.Now()
		now := time.Now().Unix()
		rec.LastUsedAt = &now
		_ = s.saveRaw(rec)
	}
	s.mu.Unlock()

	return &User{
		ID:             adminID,
		Username:       "ai-agent",
		Role:           "admin",
		AllowedDevices: []string{},
		IsAgent:        true,
		AllowHighRisk:  rec.AllowHighRisk,
		AutoRollback:   rec.AutoRollback,
	}, nil
}

// AuthorizeDockerAgentRequest enforces tiered permission & secret-leak guardrails for AI Agent Bearer tokens.
func AuthorizeDockerAgentRequest(method, path string, bodyBytes []byte, allowHighRisk bool) *AgentAuthError {
	m := strings.ToUpper(method)
	p := strings.TrimRight(path, "/")
	if p == "" {
		p = "/"
	}
	if p == "/api/agent/policy" && m == "GET" {
		return nil
	}

	forbiddenPrefixes := []string{
		"/api/agent/access",
		"/api/auth",
		"/api/users",
		"/api/gateway/proxy/credentials",
		"/api/ai/settings",
		"/api/github-sync",
		"/sub/",
	}
	for _, prefix := range forbiddenPrefixes {
		trimmedPrefix := strings.TrimRight(prefix, "/")
		if p == trimmedPrefix || strings.HasPrefix(p, prefix) {
			return &AgentAuthError{
				StatusCode: http.StatusForbidden,
				Code:       "agent_forbidden",
				Detail:     "该凭证或权限管理接口不允许由 AI Agent 访问，请在 Web 管理面板手动操作",
			}
		}
	}
	if strings.HasSuffix(p, "/rotate-token") {
		return &AgentAuthError{
			StatusCode: http.StatusForbidden,
			Code:       "agent_forbidden",
			Detail:     "该凭证或权限管理接口不允许由 AI Agent 访问，请在 Web 管理面板手动操作",
		}
	}

	if allowHighRisk {
		return nil
	}

	deny := func(action string) *AgentAuthError {
		return &AgentAuthError{
			StatusCode: http.StatusForbidden,
			Code:       "agent_high_risk_blocked",
			Detail:     fmt.Sprintf("AI Agent 当前未获准执行高危操作（%s）；如确需授权，请在「网关设置 -> AI Agent」中开启「允许高危变更」", action),
		}
	}

	if m == "DELETE" && strings.HasPrefix(p, "/api/subscriptions/") {
		return deny("删除订阅来源")
	}
	if m == "PATCH" && strings.HasPrefix(p, "/api/subscriptions/") {
		if jsonBodyHasTruthyKey(bodyBytes, "url") {
			return deny("覆盖已有订阅源地址")
		}
	}
	if m == "DELETE" && strings.HasPrefix(p, "/api/combos/") {
		return deny("删除组合订阅")
	}
	if m == "POST" && p == "/api/rules/reset" {
		return deny("重置全部规则工作区")
	}
	if m == "POST" && p == "/api/rules/rule-sets" {
		return deny("新增外部远程规则集 URL")
	}
	if m == "DELETE" && strings.HasPrefix(p, "/api/rules/rule-sets/") {
		return deny("删除规则集")
	}
	if m == "PATCH" && strings.HasPrefix(p, "/api/rules/rule-sets/") {
		if jsonBodyHasTruthyKey(bodyBytes, "url") {
			return deny("修改远程规则集下载 URL")
		}
	}
	if m == "DELETE" && p == "/api/geoip/mmdb" {
		return deny("删除离线 GeoIP 数据库")
	}
	return nil
}

func jsonBodyHasTruthyKey(body []byte, key string) bool {
	if len(body) == 0 {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	switch val := v.(type) {
	case string:
		return val != ""
	case bool:
		return val
	default:
		return true
	}
}

// RedactAgentSubscriptionsPayload removes secret delivery tokens/paths from /api/subscriptions responses for AI Agents.
func RedactAgentSubscriptionsPayload(payload map[string]any) map[string]any {
	if subs, ok := payload["subscriptions"].([]map[string]any); ok {
		for _, item := range subs {
			delete(item, "deliveryPaths")
			delete(item, "deliveryToken")
		}
	}
	if subsAny, ok := payload["subscriptions"].([]any); ok {
		for _, raw := range subsAny {
			if item, ok := raw.(map[string]any); ok {
				delete(item, "deliveryPaths")
				delete(item, "deliveryToken")
			}
		}
	}
	if pool, ok := payload["gatewayPool"].(map[string]any); ok {
		delete(pool, "deliveryPaths")
		delete(pool, "deliveryToken")
	}
	return payload
}

// RedactAgentCombosPayload strips secret delivery tokens/paths from /api/combos responses for AI Agents.
func RedactAgentCombosPayload(items []map[string]any) []map[string]any {
	for _, item := range items {
		delete(item, "deliveryPaths")
		delete(item, "deliveryToken")
	}
	return items
}

// ShouldAgentRollback checks whether automatic rollback should run on an Agent-initiated change.
func ShouldAgentRollback(r *http.Request, user *User) bool {
	if user == nil || !user.IsAgent {
		return false
	}
	hdr := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Egresscope-Rollback")))
	switch hdr {
	case "0", "false", "off":
		return false
	case "1", "true", "on":
		return true
	default:
		return user.AutoRollback
	}
}

// Cookie helpers for auth handlers.
func setSessionCookie(w http.ResponseWriter, token string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   sessionTTLSeconds,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

func clearSessionCookies(w http.ResponseWriter) {
	for _, name := range []string{sessionCookieName, legacyCookieName} {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
	}
}

func readSessionCookie(r *http.Request) string {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		return c.Value
	}
	if c, err := r.Cookie(legacyCookieName); err == nil && c.Value != "" {
		return c.Value
	}
	return ""
}
