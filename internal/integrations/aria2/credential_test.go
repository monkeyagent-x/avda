package aria2

import (
	"bytes"
	"testing"
)

func TestCredentialEncryptionIsBoundToInstance(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	ciphertext, err := EncryptSecret("remote-one", "rpc-secret", key)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := DecryptSecret("remote-one", ciphertext, key)
	if err != nil || plain != "rpc-secret" {
		t.Fatalf("DecryptSecret() = %q, %v", plain, err)
	}
	if _, err := DecryptSecret("remote-two", ciphertext, key); err == nil {
		t.Fatal("ciphertext decrypted under a different instance ID")
	}
	if _, err := DecryptSecret("remote-one", ciphertext, bytes.Repeat([]byte{0x24}, 32)); err == nil {
		t.Fatal("ciphertext decrypted under a different key")
	}
	ciphertext[len(ciphertext)-1] ^= 0xff
	if _, err := DecryptSecret("remote-one", ciphertext, key); err == nil {
		t.Fatal("tampered ciphertext decrypted")
	}
}

func TestCredentialRejectsInvalidSecretAndKey(t *testing.T) {
	for _, tc := range []struct {
		id     string
		secret string
		key    []byte
	}{
		{id: "id", secret: "secret", key: []byte("short")},
		{id: "id", secret: "bad\nsecret", key: bytes.Repeat([]byte{1}, 32)},
		{id: "", secret: "secret", key: bytes.Repeat([]byte{1}, 32)},
	} {
		if _, err := EncryptSecret(tc.id, tc.secret, tc.key); err == nil {
			t.Errorf("EncryptSecret(%q, %q, %d bytes) unexpectedly succeeded", tc.id, tc.secret, len(tc.key))
		}
	}
}
