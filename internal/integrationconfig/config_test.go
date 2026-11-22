package integrationconfig

import (
	"bytes"
	"testing"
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
