package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuthUsersSessionsAndAPIKeys(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	has, err := st.HasAuthUsers()
	if err != nil || has {
		t.Fatalf("expected no users initially, got has=%v err=%v", has, err)
	}

	user, err := st.CreateInitialAdmin("admin", "管理员", "secret-pass-123")
	if err != nil {
		t.Fatalf("CreateInitialAdmin: %v", err)
	}
	if user.Username != "admin" || user.DisplayName != "管理员" || user.Role != "admin" {
		t.Fatalf("unexpected user: %+v", user)
	}

	// Second initial admin creation must fail with ErrConflict.
	if _, err := st.CreateInitialAdmin("other", "Other", "secret-pass-456"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate initial admin, got %v", err)
	}

	// AuthenticateUser works case-insensitively and rejects wrong password.
	if _, err := st.AuthenticateUser("ADMIN", "secret-pass-123"); err != nil {
		t.Fatalf("AuthenticateUser valid: %v", err)
	}
	if _, err := st.AuthenticateUser("admin", "wrong-pass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}

	// Session lifecycle.
	token, ses, err := st.CreateSession(user.ID, "Mozilla/5.0", "127.0.0.1", time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if !strings.HasPrefix(token, "avdas_") {
		t.Fatalf("unexpected session token prefix: %q", token)
	}
	gotSes, gotUser, err := st.AuthenticateSession(token)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}
	if gotSes.ID != ses.ID || gotUser.ID != user.ID {
		t.Fatalf("session/user mismatch: %+v %+v", gotSes, gotUser)
	}
	sessions, err := st.ListUserSessions(user.ID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("ListUserSessions: len=%d err=%v", len(sessions), err)
	}
	if err := st.DeleteSessionByToken(token); err != nil {
		t.Fatalf("DeleteSessionByToken: %v", err)
	}
	if _, _, err := st.AuthenticateSession(token); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid after delete, got %v", err)
	}

	// Password change.
	if err := st.UpdateUserPassword(user.ID, "wrong", "new-password-123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for wrong current password, got %v", err)
	}
	if err := st.UpdateUserPassword(user.ID, "secret-pass-123", "new-password-123"); err != nil {
		t.Fatalf("UpdateUserPassword: %v", err)
	}
	if _, err := st.AuthenticateUser("admin", "new-password-123"); err != nil {
		t.Fatalf("AuthenticateUser after password update: %v", err)
	}

	// API key lifecycle.
	exp := time.Now().UTC().Add(24 * time.Hour)
	created, err := st.CreateAPIKey("media-agent", user.ID, &exp)
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if !strings.HasPrefix(created.Secret, "avdak_") || !strings.HasPrefix(created.Secret, created.KeyPrefix) {
		t.Fatalf("unexpected api key format: %+v", created)
	}
	authKey, err := st.AuthenticateAPIKey(created.Secret)
	if err != nil {
		t.Fatalf("AuthenticateAPIKey: %v", err)
	}
	if authKey.ID != created.ID || authKey.Name != "media-agent" || authKey.LastUsedAt == "" {
		t.Fatalf("unexpected authenticated key: %+v", authKey)
	}
	keys, err := st.ListAPIKeys()
	if err != nil || len(keys) != 1 {
		t.Fatalf("ListAPIKeys: len=%d err=%v", len(keys), err)
	}
	if err := st.RevokeAPIKey(created.ID); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if _, err := st.AuthenticateAPIKey(created.Secret); !errors.Is(err, ErrAPIKeyInvalid) {
		t.Fatalf("expected ErrAPIKeyInvalid after revoke, got %v", err)
	}
	keys, err = st.ListAPIKeys()
	if err != nil || len(keys) != 0 {
		t.Fatalf("expected 0 active keys after revoke, got %d err=%v", len(keys), err)
	}
}
