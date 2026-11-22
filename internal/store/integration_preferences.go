package store

import (
	"errors"
	"fmt"
	"strings"
)

const maxIntegrationPreferenceValue = 256

// IntegrationPreference reads a small non-secret integration setting. Secret
// credentials belong in integration_credentials and must be encrypted first.
func (s *Store) IntegrationPreference(key string) (string, error) {
	if err := validateIntegrationPreference(key, ""); err != nil {
		return "", err
	}
	var value string
	err := s.db.QueryRow("SELECT value FROM integration_preferences WHERE key=?", key).Scan(&value)
	return value, err
}

// SaveIntegrationPreference stores a non-secret integration preference.
func (s *Store) SaveIntegrationPreference(key, value string) error {
	if err := validateIntegrationPreference(key, value); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO integration_preferences(key,value,updated_at)
		VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, value, stamp())
	return err
}

// DeleteIntegrationPreference removes a preference; deleting a missing key is
// safe and idempotent.
func (s *Store) DeleteIntegrationPreference(key string) error {
	if err := validateIntegrationPreference(key, ""); err != nil {
		return err
	}
	_, err := s.db.Exec("DELETE FROM integration_preferences WHERE key=?", key)
	return err
}

func validateIntegrationPreference(key, value string) error {
	if len(key) == 0 || len(key) > maxIntegrationCredentialName || len(value) > maxIntegrationPreferenceValue || strings.TrimSpace(key) != key {
		return fmt.Errorf("invalid integration preference")
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return errors.New("invalid integration preference")
		}
	}
	return nil
}
