package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrSessionInvalid     = errors.New("session invalid or expired")
	ErrAPIKeyInvalid      = errors.New("api key invalid or revoked")
	usernamePattern       = regexp.MustCompile(`^[a-zA-Z0-9._-]{2,32}$`)
)

const (
	sessionTokenPrefix = "avdas_"
	apiKeyPrefix       = "avdak_"
)

type AuthUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	LastLoginAt string `json:"last_login_at,omitempty"`
}

type AuthSession struct {
	ID         string `json:"id"`
	UserID     string `json:"user_id"`
	UserAgent  string `json:"user_agent"`
	IPAddress  string `json:"ip_address"`
	CreatedAt  string `json:"created_at"`
	LastSeenAt string `json:"last_seen_at"`
	ExpiresAt  string `json:"expires_at"`
	Current    bool   `json:"current,omitempty"`
}

type APIKey struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	KeyPrefix  string   `json:"key_prefix"`
	UserID     string   `json:"user_id,omitempty"`
	Scopes     []string `json:"scopes"`
	CreatedAt  string   `json:"created_at"`
	LastUsedAt string   `json:"last_used_at,omitempty"`
	ExpiresAt  string   `json:"expires_at,omitempty"`
	RevokedAt  string   `json:"revoked_at,omitempty"`
}

type CreatedAPIKey struct {
	APIKey
	Secret string `json:"secret"`
}

func randomSecret(prefix string, numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

func randomID(prefix string) (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func validateUsername(username string) (string, error) {
	trimmed := strings.TrimSpace(username)
	if !usernamePattern.MatchString(trimmed) {
		return "", errors.New("用户名需为 2–32 位字母、数字、点、下划线或短横线")
	}
	return trimmed, nil
}

func validatePassword(password string) error {
	if len(password) < 8 || len(password) > 128 {
		return errors.New("密码长度需在 8 到 128 个字符之间")
	}
	return nil
}

func (s *Store) CountAuthUsers() (int, error) {
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM auth_users").Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Store) HasAuthUsers() (bool, error) {
	n, err := s.CountAuthUsers()
	return n > 0, err
}

func (s *Store) CreateInitialAdmin(username, displayName, password string) (AuthUser, error) {
	cleanUsername, err := validateUsername(username)
	if err != nil {
		return AuthUser{}, err
	}
	if err := validatePassword(password); err != nil {
		return AuthUser{}, err
	}
	cleanDisplay := strings.TrimSpace(displayName)
	if cleanDisplay == "" {
		cleanDisplay = cleanUsername
	}
	if len([]rune(cleanDisplay)) > 64 {
		return AuthUser{}, errors.New("显示名称过长")
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return AuthUser{}, err
	}
	id, err := randomID("usr_")
	if err != nil {
		return AuthUser{}, err
	}
	now := stamp()
	user := AuthUser{
		ID:          id,
		Username:    cleanUsername,
		DisplayName: cleanDisplay,
		Role:        "admin",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	err = s.withTx(func(tx *sql.Tx) error {
		var existing int
		if err := tx.QueryRow("SELECT COUNT(*) FROM auth_users").Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			return ErrConflict
		}
		_, err := tx.Exec(
			`INSERT INTO auth_users(id,username,display_name,role,password_hash,created_at,updated_at,last_login_at)
			 VALUES(?,?,?,'admin',?,?,?,'')`,
			user.ID, user.Username, user.DisplayName, string(hashed), user.CreatedAt, user.UpdatedAt,
		)
		return err
	})
	if err != nil {
		return AuthUser{}, err
	}
	return user, nil
}

func (s *Store) EnsureBootstrapAdmin(username, password string) (bool, error) {
	has, err := s.HasAuthUsers()
	if err != nil || has {
		return false, err
	}
	if _, err := s.CreateInitialAdmin(username, username, password); err != nil {
		if errors.Is(err, ErrConflict) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *Store) AuthenticateUser(username, password string) (AuthUser, error) {
	cleanUsername := strings.TrimSpace(username)
	if cleanUsername == "" || password == "" {
		return AuthUser{}, ErrInvalidCredentials
	}
	var user AuthUser
	var passwordHash string
	err := s.db.QueryRow(
		`SELECT id,username,display_name,role,password_hash,created_at,updated_at,last_login_at
		 FROM auth_users WHERE LOWER(username)=LOWER(?)`,
		cleanUsername,
	).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Role, &passwordHash, &user.CreatedAt, &user.UpdatedAt, &user.LastLoginAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthUser{}, ErrInvalidCredentials
	}
	if err != nil {
		return AuthUser{}, err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)); err != nil {
		return AuthUser{}, ErrInvalidCredentials
	}
	now := stamp()
	user.LastLoginAt = now
	_, _ = s.db.Exec("UPDATE auth_users SET last_login_at=? WHERE id=?", now, user.ID)
	return user, nil
}

func (s *Store) GetAuthUser(id string) (AuthUser, error) {
	var user AuthUser
	err := s.db.QueryRow(
		`SELECT id,username,display_name,role,created_at,updated_at,last_login_at FROM auth_users WHERE id=?`,
		id,
	).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Role, &user.CreatedAt, &user.UpdatedAt, &user.LastLoginAt)
	return user, err
}

func (s *Store) UpdateUserPassword(userID, currentPassword, newPassword string) error {
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	var passwordHash string
	err := s.db.QueryRow("SELECT password_hash FROM auth_users WHERE id=?", userID).Scan(&passwordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidCredentials
	}
	if err != nil {
		return err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(currentPassword)); err != nil {
		return ErrInvalidCredentials
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE auth_users SET password_hash=?, updated_at=? WHERE id=?", string(hashed), stamp(), userID)
	return err
}

func (s *Store) CreateSession(userID, userAgent, ipAddress string, ttl time.Duration) (string, AuthSession, error) {
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	token, err := randomSecret(sessionTokenPrefix, 32)
	if err != nil {
		return "", AuthSession{}, err
	}
	id, err := randomID("ses_")
	if err != nil {
		return "", AuthSession{}, err
	}
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	expStr := now.Add(ttl).Format(time.RFC3339Nano)
	ua := strings.TrimSpace(userAgent)
	if len(ua) > 256 {
		ua = ua[:256]
	}
	ip := strings.TrimSpace(ipAddress)
	if len(ip) > 64 {
		ip = ip[:64]
	}
	// Best-effort cleanup of expired sessions.
	_, _ = s.db.Exec("DELETE FROM auth_sessions WHERE expires_at <= ?", nowStr)

	session := AuthSession{
		ID:         id,
		UserID:     userID,
		UserAgent:  ua,
		IPAddress:  ip,
		CreatedAt:  nowStr,
		LastSeenAt: nowStr,
		ExpiresAt:  expStr,
	}
	_, err = s.db.Exec(
		`INSERT INTO auth_sessions(id,user_id,token_hash,user_agent,ip_address,created_at,last_seen_at,expires_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		session.ID, session.UserID, hashToken(token), session.UserAgent, session.IPAddress, session.CreatedAt, session.LastSeenAt, session.ExpiresAt,
	)
	if err != nil {
		return "", AuthSession{}, err
	}
	return token, session, nil
}

func (s *Store) AuthenticateSession(token string) (AuthSession, AuthUser, error) {
	if !strings.HasPrefix(token, sessionTokenPrefix) {
		return AuthSession{}, AuthUser{}, ErrSessionInvalid
	}
	var session AuthSession
	var user AuthUser
	err := s.db.QueryRow(
		`SELECT s.id,s.user_id,s.user_agent,s.ip_address,s.created_at,s.last_seen_at,s.expires_at,
		        u.id,u.username,u.display_name,u.role,u.created_at,u.updated_at,u.last_login_at
		 FROM auth_sessions s
		 JOIN auth_users u ON u.id = s.user_id
		 WHERE s.token_hash = ?`,
		hashToken(token),
	).Scan(
		&session.ID, &session.UserID, &session.UserAgent, &session.IPAddress, &session.CreatedAt, &session.LastSeenAt, &session.ExpiresAt,
		&user.ID, &user.Username, &user.DisplayName, &user.Role, &user.CreatedAt, &user.UpdatedAt, &user.LastLoginAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthSession{}, AuthUser{}, ErrSessionInvalid
	}
	if err != nil {
		return AuthSession{}, AuthUser{}, err
	}
	now := time.Now().UTC()
	exp, err := time.Parse(time.RFC3339Nano, session.ExpiresAt)
	if err != nil || !exp.After(now) {
		_, _ = s.db.Exec("DELETE FROM auth_sessions WHERE id=?", session.ID)
		return AuthSession{}, AuthUser{}, ErrSessionInvalid
	}
	lastSeen, parseErr := time.Parse(time.RFC3339Nano, session.LastSeenAt)
	if parseErr != nil || now.Sub(lastSeen) >= time.Minute {
		nowStr := now.Format(time.RFC3339Nano)
		session.LastSeenAt = nowStr
		_, _ = s.db.Exec("UPDATE auth_sessions SET last_seen_at=? WHERE id=?", nowStr, session.ID)
	}
	return session, user, nil
}

func (s *Store) ListUserSessions(userID string) ([]AuthSession, error) {
	nowStr := stamp()
	return queryAll(
		s.db,
		`SELECT id,user_id,user_agent,ip_address,created_at,last_seen_at,expires_at
		 FROM auth_sessions
		 WHERE user_id=? AND expires_at > ?
		 ORDER BY last_seen_at DESC`,
		func(rows *sql.Rows) (AuthSession, error) {
			var ses AuthSession
			err := rows.Scan(&ses.ID, &ses.UserID, &ses.UserAgent, &ses.IPAddress, &ses.CreatedAt, &ses.LastSeenAt, &ses.ExpiresAt)
			return ses, err
		},
		userID, nowStr,
	)
}

func (s *Store) DeleteSessionByToken(token string) error {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	_, err := s.db.Exec("DELETE FROM auth_sessions WHERE token_hash=?", hashToken(token))
	return err
}

func (s *Store) DeleteSessionByID(userID, sessionID string) error {
	res, err := s.db.Exec("DELETE FROM auth_sessions WHERE id=? AND user_id=?", sessionID, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) DeleteOtherSessions(userID, keepSessionID string) error {
	if keepSessionID == "" {
		_, err := s.db.Exec("DELETE FROM auth_sessions WHERE user_id=?", userID)
		return err
	}
	_, err := s.db.Exec("DELETE FROM auth_sessions WHERE user_id=? AND id!=?", userID, keepSessionID)
	return err
}

func (s *Store) CreateAPIKey(name, userID string, expiresAt *time.Time) (CreatedAPIKey, error) {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" || len([]rune(cleanName)) > 64 {
		return CreatedAPIKey{}, errors.New("API Key 名称需为 1–64 个字符")
	}
	secret, err := randomSecret(apiKeyPrefix, 32)
	if err != nil {
		return CreatedAPIKey{}, err
	}
	id, err := randomID("key_")
	if err != nil {
		return CreatedAPIKey{}, err
	}
	now := stamp()
	expStr := ""
	if expiresAt != nil && !expiresAt.IsZero() {
		if !expiresAt.After(time.Now().UTC()) {
			return CreatedAPIKey{}, errors.New("过期时间必须晚于当前时间")
		}
		expStr = expiresAt.UTC().Format(time.RFC3339Nano)
	}
	prefix := secret
	if len(prefix) > 14 {
		prefix = prefix[:14]
	}
	scopes := []string{"*"}
	scopesRaw, _ := json.Marshal(scopes)
	key := APIKey{
		ID:        id,
		Name:      cleanName,
		KeyPrefix: prefix,
		UserID:    userID,
		Scopes:    scopes,
		CreatedAt: now,
		ExpiresAt: expStr,
	}
	_, err = s.db.Exec(
		`INSERT INTO api_keys(id,name,key_prefix,key_hash,user_id,scopes_json,created_at,last_used_at,expires_at,revoked_at)
		 VALUES(?,?,?,?,?,?,?,'',?,'')`,
		key.ID, key.Name, key.KeyPrefix, hashToken(secret), key.UserID, string(scopesRaw), key.CreatedAt, key.ExpiresAt,
	)
	if err != nil {
		return CreatedAPIKey{}, err
	}
	return CreatedAPIKey{APIKey: key, Secret: secret}, nil
}

func (s *Store) ListAPIKeys() ([]APIKey, error) {
	return queryAll(
		s.db,
		`SELECT id,name,key_prefix,user_id,scopes_json,created_at,last_used_at,expires_at,revoked_at
		 FROM api_keys
		 WHERE revoked_at = ''
		 ORDER BY created_at DESC`,
		func(rows *sql.Rows) (APIKey, error) {
			var item APIKey
			var scopesRaw string
			if err := rows.Scan(&item.ID, &item.Name, &item.KeyPrefix, &item.UserID, &scopesRaw, &item.CreatedAt, &item.LastUsedAt, &item.ExpiresAt, &item.RevokedAt); err != nil {
				return item, err
			}
			if err := json.Unmarshal([]byte(scopesRaw), &item.Scopes); err != nil || len(item.Scopes) == 0 {
				item.Scopes = []string{"*"}
			}
			return item, nil
		},
	)
}

func (s *Store) HasActiveAPIKeys() (bool, error) {
	var count int
	nowStr := stamp()
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM api_keys WHERE revoked_at = '' AND (expires_at = '' OR expires_at > ?)`,
		nowStr,
	).Scan(&count)
	return count > 0, err
}

func (s *Store) AuthenticateAPIKey(rawKey string) (APIKey, error) {
	if !strings.HasPrefix(rawKey, apiKeyPrefix) {
		return APIKey{}, ErrAPIKeyInvalid
	}
	var item APIKey
	var scopesRaw string
	err := s.db.QueryRow(
		`SELECT id,name,key_prefix,user_id,scopes_json,created_at,last_used_at,expires_at,revoked_at
		 FROM api_keys
		 WHERE key_hash = ? AND revoked_at = ''`,
		hashToken(rawKey),
	).Scan(&item.ID, &item.Name, &item.KeyPrefix, &item.UserID, &scopesRaw, &item.CreatedAt, &item.LastUsedAt, &item.ExpiresAt, &item.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return APIKey{}, ErrAPIKeyInvalid
	}
	if err != nil {
		return APIKey{}, err
	}
	now := time.Now().UTC()
	if item.ExpiresAt != "" {
		exp, parseErr := time.Parse(time.RFC3339Nano, item.ExpiresAt)
		if parseErr != nil || !exp.After(now) {
			return APIKey{}, ErrAPIKeyInvalid
		}
	}
	if err := json.Unmarshal([]byte(scopesRaw), &item.Scopes); err != nil || len(item.Scopes) == 0 {
		item.Scopes = []string{"*"}
	}
	lastUsed, parseErr := time.Parse(time.RFC3339Nano, item.LastUsedAt)
	if item.LastUsedAt == "" || parseErr != nil || now.Sub(lastUsed) >= time.Minute {
		nowStr := now.Format(time.RFC3339Nano)
		item.LastUsedAt = nowStr
		_, _ = s.db.Exec("UPDATE api_keys SET last_used_at=? WHERE id=?", nowStr, item.ID)
	}
	return item, nil
}

func (s *Store) RevokeAPIKey(id string) error {
	res, err := s.db.Exec("UPDATE api_keys SET revoked_at=? WHERE id=? AND revoked_at=''", stamp(), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
