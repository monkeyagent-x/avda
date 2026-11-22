package aria2

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"io"
)

const (
	credentialMagic   = "AVAR"
	credentialVersion = byte(1)
	credentialNonce   = 12
)

var ErrCredential = errors.New("aria2 credential cannot be encrypted or decrypted")

func EncryptSecret(instanceID, secret string, key []byte) ([]byte, error) {
	if instanceID == "" || len(instanceID) > 64 || secret == "" || hasControl(secret) || len(secret) > 4096 || len(key) != 32 {
		return nil, ErrCredential
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrCredential
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrCredential
	}
	nonce := make([]byte, credentialNonce)
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, ErrCredential
	}
	ciphertext := aead.Seal(nil, nonce, []byte(secret), credentialAAD(instanceID))
	result := make([]byte, 0, len(credentialMagic)+1+len(nonce)+len(ciphertext))
	result = append(result, credentialMagic...)
	result = append(result, credentialVersion)
	result = append(result, nonce...)
	result = append(result, ciphertext...)
	return result, nil
}

func DecryptSecret(instanceID string, ciphertext, key []byte) (string, error) {
	headerLength := len(credentialMagic) + 1 + credentialNonce
	if instanceID == "" || len(instanceID) > 64 || len(key) != 32 || len(ciphertext) <= headerLength+16 ||
		string(ciphertext[:len(credentialMagic)]) != credentialMagic || ciphertext[len(credentialMagic)] != credentialVersion {
		return "", ErrCredential
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", ErrCredential
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrCredential
	}
	nonce := ciphertext[len(credentialMagic)+1 : headerLength]
	plaintext, err := aead.Open(nil, nonce, ciphertext[headerLength:], credentialAAD(instanceID))
	if err != nil || len(plaintext) == 0 || len(plaintext) > 4096 || hasControl(string(plaintext)) {
		return "", ErrCredential
	}
	return string(plaintext), nil
}

func credentialAAD(instanceID string) []byte {
	return []byte("avda/aria2-rpc/" + instanceID + "/v1")
}
