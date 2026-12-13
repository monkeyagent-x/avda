package integrationconfig

import (
	"bytes"
	"slices"
	"testing"

	"avda/internal/integrations/mediaserver"
)

func TestEncryptedConfigRoundTripAndRedactsSecretsFromStoredBytes(t *testing.T) {
	var config Config
	config.Notion.Token = "secret-notion-token"
	config.Notion.DataSourceID = "91e4b31c-6598-4c1e-8de5-fd6b2cedb831"
	config.Jellyfin.APIKey = "secret-jellyfin-key"
	config.MetaTube.Token = "secret-metatube-token"
	config.JavLibrary.Cookie = "userid=secret-user; session=secret-session"
	key := bytes.Repeat([]byte{0x42}, 32)
	blob, err := Encrypt(config, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{config.Notion.Token, config.Jellyfin.APIKey, config.MetaTube.Token, "secret-session"} {
		if bytes.Contains(blob, []byte(secret)) {
			t.Fatal("configuration secret appeared in ciphertext")
		}
	}
	got, err := Decrypt(blob, key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Notion.Token != config.Notion.Token || got.Notion.DataSourceID != config.Notion.DataSourceID || got.Jellyfin.APIKey != config.Jellyfin.APIKey || got.MetaTube.Token != config.MetaTube.Token || got.JavLibrary.Cookie != config.JavLibrary.Cookie {
		t.Fatalf("round-trip config did not match: %#v", got)
	}
	if _, err := Decrypt(blob, bytes.Repeat([]byte{0x43}, 32)); err == nil {
		t.Fatal("wrong encryption key was accepted")
	}
}

func TestMediaServersMigrationAndRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{0x5A}, 32)

	// Case 1: Legacy auto migration (MediaServers == nil, legacy configured)
	var legacy Config
	legacy.Jellyfin.URL = "http://127.0.0.1:8096"
	legacy.Jellyfin.APIKey = "legacy-jf-key"
	legacy.Jellyfin.UserID = "legacy-user"
	legacyNorm := Normalize(legacy)
	if len(legacyNorm.MediaServers) != 1 {
		t.Fatalf("expected 1 migrated media server, got %d", len(legacyNorm.MediaServers))
	}
	inst := legacyNorm.MediaServers[0]
	if inst.ID != mediaserver.DefaultInstanceID || inst.Name != "jellyfin" || !inst.Enabled || inst.URL != legacy.Jellyfin.URL || inst.APIKey != legacy.Jellyfin.APIKey {
		t.Fatalf("unexpected migrated instance: %+v", inst)
	}

	// Case 2: Legacy not configured (MediaServers == nil, no legacy settings)
	var emptyLegacy Config
	emptyNorm := Normalize(emptyLegacy)
	if len(emptyNorm.MediaServers) != 0 {
		t.Fatalf("expected 0 media servers for empty legacy, got %d", len(emptyNorm.MediaServers))
	}

	// Case 3: Explicit empty list must NOT migrate
	var explicitEmpty Config
	explicitEmpty.MediaServers = []MediaServerInstance{}
	explicitEmpty.Jellyfin.URL = "http://127.0.0.1:8096"
	explicitEmptyNorm := Normalize(explicitEmpty)
	if len(explicitEmptyNorm.MediaServers) != 0 {
		t.Fatalf("explicit empty list migrated unexpectedly: %+v", explicitEmptyNorm.MediaServers)
	}

	// Encrypted round-trip with multiple instances
	var multi Config
	multi.MediaServers = []MediaServerInstance{
		{
			ID:      mediaserver.DefaultInstanceID,
			Name:    "Default Jellyfin",
			Enabled: true,
			MediaServerConfig: MediaServerConfig{
				Provider: ProviderJellyfin,
				URL:      "http://127.0.0.1:8096",
				APIKey:   "secret-jf-key",
				UserID:   "jf-user",
				PathMapping: mediaserver.PathMapping{
					MediaServerPrefix: "/remote/path",
					LocalPrefix:       "/local/path",
				},
				LibraryFilter: mediaserver.LibraryFilter{
					Mode:       mediaserver.LibraryFilterInclude,
					LibraryIDs: []string{"lib-adult-1", "lib-adult-2"},
				},
			},
		},
		{
			ID:      "ms_1234567890abcdef",
			Name:    "Secondary Emby",
			Enabled: false,
			MediaServerConfig: MediaServerConfig{
				Provider: ProviderEmby,
				URL:      "http://127.0.0.1:8097",
				APIKey:   "secret-emby-key",
				UserID:   "emby-user",
				LibraryFilter: mediaserver.LibraryFilter{
					Mode:       mediaserver.LibraryFilterExclude,
					LibraryIDs: []string{"lib-anime"},
				},
			},
		},
	}

	if err := Validate(multi); err != nil {
		t.Fatalf("multi-instance validation failed: %v", err)
	}

	blob, err := Encrypt(multi, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-jf-key", "secret-emby-key"} {
		if bytes.Contains(blob, []byte(secret)) {
			t.Fatalf("secret %q appeared in ciphertext", secret)
		}
	}

	decrypted, err := Decrypt(blob, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(decrypted.MediaServers) != 2 {
		t.Fatalf("expected 2 decrypted media servers, got %d", len(decrypted.MediaServers))
	}
	if !slices.EqualFunc(multi.MediaServers, decrypted.MediaServers, func(a, b MediaServerInstance) bool {
		return a.Equal(b)
	}) {
		t.Fatalf("decrypted instances do not match: expected %+v, got %+v", multi.MediaServers, decrypted.MediaServers)
	}

	// MediaServerInstances export
	exported := decrypted.MediaServerInstances()
	if len(exported) != 2 {
		t.Fatalf("expected 2 exported instances, got %d", len(exported))
	}
	if exported[0].ID != mediaserver.DefaultInstanceID || exported[0].Name != "Default Jellyfin" || !exported[0].Enabled || exported[0].Connection.URL != "http://127.0.0.1:8096" {
		t.Fatalf("unexpected exported instance 0: %+v", exported[0])
	}
	if exported[1].ID != "ms_1234567890abcdef" || exported[1].Name != "Secondary Emby" || exported[1].Enabled || exported[1].Connection.Provider != ProviderEmby {
		t.Fatalf("unexpected exported instance 1: %+v", exported[1])
	}
}

func TestValidateMediaServersLimitsAndFormat(t *testing.T) {
	var c Config
	c.MediaServers = []MediaServerInstance{
		{
			ID:      "invalid-id",
			Name:    "Invalid",
			Enabled: true,
			MediaServerConfig: MediaServerConfig{
				Provider: ProviderJellyfin,
			},
		},
	}
	if err := Validate(c); err == nil {
		t.Fatal("expected error for invalid ID")
	}

	// Empty name
	c.MediaServers[0].ID = mediaserver.DefaultInstanceID
	c.MediaServers[0].Name = "  "
	if err := Validate(c); err == nil {
		t.Fatal("expected error for empty name")
	}

	// Duplicate ID
	c.MediaServers[0].Name = "Valid Name"
	c.MediaServers = append(c.MediaServers, MediaServerInstance{
		ID:      mediaserver.DefaultInstanceID,
		Name:    "Another Default",
		Enabled: false,
		MediaServerConfig: MediaServerConfig{
			Provider: ProviderJellyfin,
		},
	})
	if err := Validate(c); err == nil {
		t.Fatal("expected error for duplicate ID")
	}
}
