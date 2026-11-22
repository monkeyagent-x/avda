package store

import (
	"errors"
	"fmt"
)

const (
	maxIntegrationCredentialName       = 64
	maxIntegrationCredentialCiphertext = 128 * 1024
)

// SaveIntegrationCredential stores an already-encrypted credential blob.
// Encryption and key management belong to the caller; plaintext must never be
// passed to this method.
func (s *Store) SaveIntegrationCredential(name string, ciphertext []byte) error {
	if err := validateIntegrationCredentialName(name); err != nil {
		return err
	}
	if len(ciphertext) == 0 || len(ciphertext) > maxIntegrationCredentialCiphertext {
		return fmt.Errorf("credential ciphertext must contain 1 to %d bytes", maxIntegrationCredentialCiphertext)
	}

	// Copy the caller-owned buffer so a concurrent caller mutation cannot alter
	// the bytes while the database driver is binding the BLOB.
	blob := append([]byte(nil), ciphertext...)
	_, err := s.db.Exec(`INSERT INTO integration_credentials(name, ciphertext, updated_at)
		VALUES(?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET ciphertext=excluded.ciphertext, updated_at=excluded.updated_at`,
		name, blob, stamp())
	return err
}

// LoadIntegrationCredential returns the encrypted blob for name. It returns
// sql.ErrNoRows when no credential with that name exists.
func (s *Store) LoadIntegrationCredential(name string) ([]byte, error) {
	if err := validateIntegrationCredentialName(name); err != nil {
		return nil, err
	}
	var ciphertext []byte
	err := s.db.QueryRow("SELECT ciphertext FROM integration_credentials WHERE name=?", name).Scan(&ciphertext)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), ciphertext...), nil
}

// DeleteIntegrationCredential removes the encrypted blob for name. Deleting a
// missing credential is successful, making cleanup safe to repeat.
func (s *Store) DeleteIntegrationCredential(name string) error {
	if err := validateIntegrationCredentialName(name); err != nil {
		return err
	}
	_, err := s.db.Exec("DELETE FROM integration_credentials WHERE name=?", name)
	return err
}

// SaveIntegrationCredentialWithPreference atomically stores encrypted
// credential bytes and the non-secret active-mode preference. The plaintext
// credential must never be passed to this method.
func (s *Store) SaveIntegrationCredentialWithPreference(name string, ciphertext []byte, preferenceKey, preferenceValue string) error {
	if err := validateIntegrationCredentialName(name); err != nil {
		return err
	}
	if len(ciphertext) == 0 || len(ciphertext) > maxIntegrationCredentialCiphertext {
		return fmt.Errorf("credential ciphertext must contain 1 to %d bytes", maxIntegrationCredentialCiphertext)
	}
	if err := validateIntegrationPreference(preferenceKey, preferenceValue); err != nil {
		return err
	}
	blob := append([]byte(nil), ciphertext...)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO integration_credentials(name,ciphertext,updated_at) VALUES(?,?,?)
		ON CONFLICT(name) DO UPDATE SET ciphertext=excluded.ciphertext,updated_at=excluded.updated_at`, name, blob, stamp()); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO integration_preferences(key,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, preferenceKey, preferenceValue, stamp()); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteIntegrationCredentialAndPreference atomically removes one stored
// credential and its selected-authentication-mode preference.
func (s *Store) DeleteIntegrationCredentialAndPreference(name, preferenceKey string) error {
	if err := validateIntegrationCredentialName(name); err != nil {
		return err
	}
	if err := validateIntegrationPreference(preferenceKey, ""); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM integration_credentials WHERE name=?", name); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM integration_preferences WHERE key=?", preferenceKey); err != nil {
		return err
	}
	return tx.Commit()
}

func validateIntegrationCredentialName(name string) error {
	if len(name) == 0 || len(name) > maxIntegrationCredentialName {
		return errors.New("credential name must contain 1 to 64 ASCII letters, digits, '.', '_' or '-'")
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return errors.New("credential name must contain 1 to 64 ASCII letters, digits, '.', '_' or '-'")
		}
	}
	return nil
}
