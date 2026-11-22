package store

import (
	"errors"
	"fmt"
	"strings"
)

const (
	maxAria2Instances         = 16
	maxAria2InstanceIDBytes   = 64
	maxAria2InstanceNameBytes = 256
	maxAria2RPCURLBytes       = 2048
	maxAria2CiphertextBytes   = 8192
)

type Aria2Instance struct {
	ID               string
	Name             string
	RPCURL           string
	Enabled          bool
	SecretCiphertext []byte
}

func (s *Store) ListAria2Instances() ([]Aria2Instance, error) {
	rows, err := s.db.Query(`SELECT id,name,rpc_url,enabled,secret_ciphertext FROM aria2_instances ORDER BY updated_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	instances := make([]Aria2Instance, 0)
	for rows.Next() {
		var instance Aria2Instance
		var enabled int
		if err := rows.Scan(&instance.ID, &instance.Name, &instance.RPCURL, &enabled, &instance.SecretCiphertext); err != nil {
			return nil, err
		}
		instance.Enabled = enabled == 1
		instance.SecretCiphertext = append([]byte(nil), instance.SecretCiphertext...)
		instances = append(instances, instance)
	}
	return instances, rows.Err()
}

// SaveAria2Instances replaces the current monitor configuration. Secrets must
// already be encrypted; callers must never pass plaintext through this store.
func (s *Store) SaveAria2Instances(instances []Aria2Instance) error {
	if len(instances) > maxAria2Instances {
		return fmt.Errorf("at most %d aria2 instances are supported", maxAria2Instances)
	}
	seen := make(map[string]struct{}, len(instances))
	for _, instance := range instances {
		if err := validateAria2Instance(instance); err != nil {
			return err
		}
		if _, ok := seen[instance.ID]; ok {
			return errors.New("duplicate aria2 instance ID")
		}
		seen[instance.ID] = struct{}{}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM aria2_instances"); err != nil {
		return err
	}
	for _, instance := range instances {
		enabled := 0
		if instance.Enabled {
			enabled = 1
		}
		ciphertext := append([]byte{}, instance.SecretCiphertext...)
		if _, err = tx.Exec(`INSERT INTO aria2_instances(id,name,rpc_url,enabled,secret_ciphertext,updated_at) VALUES(?,?,?,?,?,?)`,
			instance.ID, instance.Name, instance.RPCURL, enabled, ciphertext, stamp()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func validateAria2Instance(instance Aria2Instance) error {
	if instance.ID == "" || len(instance.ID) > maxAria2InstanceIDBytes || strings.TrimSpace(instance.ID) != instance.ID ||
		instance.Name == "" || len(instance.Name) > maxAria2InstanceNameBytes || strings.TrimSpace(instance.Name) != instance.Name ||
		instance.RPCURL == "" || len(instance.RPCURL) > maxAria2RPCURLBytes || strings.TrimSpace(instance.RPCURL) != instance.RPCURL ||
		len(instance.SecretCiphertext) > maxAria2CiphertextBytes {
		return errors.New("invalid aria2 instance configuration")
	}
	return nil
}
