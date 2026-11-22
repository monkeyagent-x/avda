package store

import (
	"fmt"

	"avda/internal/domain"
)

// SaveIntegrationSettings commits the encrypted integration config, the app
// settings snapshot, and an optional non-secret preference in one transaction.
// A nil preference leaves the existing value untouched; an empty value deletes
// it. Secrets are accepted only as already-encrypted bytes.
func (s *Store) SaveIntegrationSettings(name string, ciphertext []byte, preferenceKey string, preferenceValue *string, settings domain.Settings) error {
	if err := validateIntegrationCredentialName(name); err != nil {
		return err
	}
	if len(ciphertext) == 0 || len(ciphertext) > maxIntegrationCredentialCiphertext {
		return fmt.Errorf("credential ciphertext must contain 1 to %d bytes", maxIntegrationCredentialCiphertext)
	}
	if preferenceValue != nil {
		if err := validateIntegrationPreference(preferenceKey, *preferenceValue); err != nil {
			return err
		}
	}
	encodedSettings, err := encodeSettings(settings)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO integration_credentials(name,ciphertext,updated_at) VALUES(?,?,?)
		ON CONFLICT(name) DO UPDATE SET ciphertext=excluded.ciphertext,updated_at=excluded.updated_at`, name, append([]byte(nil), ciphertext...), stamp()); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO settings(key,value) VALUES('app',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(encodedSettings)); err != nil {
		return err
	}
	if preferenceValue != nil {
		if *preferenceValue == "" {
			if _, err = tx.Exec("DELETE FROM integration_preferences WHERE key=?", preferenceKey); err != nil {
				return err
			}
		} else if _, err = tx.Exec(`INSERT INTO integration_preferences(key,value,updated_at) VALUES(?,?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, preferenceKey, *preferenceValue, stamp()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
