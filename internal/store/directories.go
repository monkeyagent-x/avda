package store

import (
	"database/sql"
	"encoding/json"
	"errors"

	"avda/internal/domain"
)

func (s *Store) DirectoryConfig() (domain.DirectoryConfig, error) {
	var raw string
	err := s.db.QueryRow("SELECT value FROM settings WHERE key='directories'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.DirectoryConfig{}, nil
	}
	var value domain.DirectoryConfig
	if err == nil {
		err = json.Unmarshal([]byte(raw), &value)
	}
	return value, err
}

func (s *Store) SaveDirectoryConfig(value domain.DirectoryConfig) error {
	value.Configured = true
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO settings(key,value) VALUES('directories',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(raw))
	return err
}

func (s *Store) ClearDirectoryConfig() error {
	_, err := s.db.Exec("DELETE FROM settings WHERE key='directories'")
	return err
}
