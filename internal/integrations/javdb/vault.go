package javdb

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	cookieVaultMagic       = "AVJC"
	cookieVaultVersion     = byte(1)
	cookieVaultHeaderSize  = len(cookieVaultMagic) + 1
	cookieVaultNonceSize   = 12
	cookieVaultTagSize     = 16
	maxVaultPlaintextBytes = 96 << 10
	maxVaultCiphertextSize = cookieVaultHeaderSize + cookieVaultNonceSize + maxVaultPlaintextBytes + cookieVaultTagSize
	maxVaultCookieBytes    = 64 << 10
)

const cookieVaultAAD = "avda/javdb-cookie-vault/v1"

var (
	// ErrVaultKey identifies a missing or incorrectly sized AES-256 key.
	ErrVaultKey = errors.New("invalid JavDB Cookie vault key")
	// ErrVaultData identifies malformed, unsupported, or undecryptable vault data.
	ErrVaultData = errors.New("invalid JavDB Cookie vault data")
	// ErrVaultInput identifies a Cookie value that failed input validation.
	ErrVaultInput = errors.New("invalid JavDB Cookie input")
	// ErrVaultPersistence is returned when the encrypted value could not be stored.
	ErrVaultPersistence = errors.New("JavDB Cookie persistence failed")
	// ErrVaultUnavailable identifies a nil, closed, or otherwise unavailable manager.
	ErrVaultUnavailable = errors.New("JavDB Cookie vault unavailable")
)

// cookieVaultPayload is the authenticated plaintext format inside the vault.
// It is never returned by an exported method; callers receive only ciphertext.
type cookieVaultPayload struct {
	Version    int                `json:"version"`
	OriginHost string             `json:"origin_host"`
	Cookies    []cookieVaultEntry `json:"cookies"`
}

type cookieVaultEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ReplaceCookiePersisted validates and checks a candidate Cookie session,
// encrypts it, and invokes persist with the versioned ciphertext before
// installing it. The callback must synchronously store or copy the supplied
// slice. If validation, checking, encryption, or persistence fails, the
// current active session remains installed. Callback errors are deliberately
// redacted.
func (m *SessionManager) ReplaceCookiePersisted(ctx context.Context, input string, key []byte, persist func([]byte) error) (CheckResult, error) {
	if m == nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if len(key) != 32 {
		return CheckResult{Status: StatusUnexpected}, ErrVaultKey
	}
	if persist == nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if !m.acquire(ctx) {
		return CheckResult{Status: statusForContextError(ctxErr(ctx))}, nil
	}
	defer m.release()
	if m.isClosed() {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}

	candidate, err := NewCookieSession(input)
	if err != nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultInput
	}
	result := m.check(ctx, candidate)
	if result.Status != StatusAuthenticated {
		_ = candidate.Close()
		return result, nil
	}
	if err := ctxErrIfSet(ctx); err != nil {
		_ = candidate.Close()
		return CheckResult{Status: statusForContextError(err)}, nil
	}

	ciphertext, err := encryptCookieSession(candidate, key)
	if err != nil {
		_ = candidate.Close()
		return result, ErrVaultData
	}
	if err := persist(ciphertext); err != nil {
		_ = candidate.Close()
		return result, ErrVaultPersistence
	}
	m.install(candidate, result.Status)
	return result, nil
}

// RestoreCookie decrypts a versioned vault blob, validates its origin and
// Cookie fields, and installs it only after an authenticated read-only JavDB
// check. The ciphertext slice is read-only and is never modified. A failed
// restore updates manager status with only the redacted check classification;
// an existing active session remains untouched. It returns ErrVaultKey or
// ErrVaultData for local key/blob failures; site and transport classifications
// are returned in CheckResult with a nil error.
func (m *SessionManager) RestoreCookie(ctx context.Context, ciphertext, key []byte) (CheckResult, error) {
	if m == nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if !m.acquire(ctx) {
		result := CheckResult{Status: statusForContextError(ctxErr(ctx))}
		m.recordVaultCheck(result.Status)
		return result, nil
	}
	defer m.release()
	if m.isClosed() {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if len(key) != 32 {
		return m.failedVaultRestore(StatusUnexpected, ErrVaultKey)
	}

	candidate, err := decryptCookieSession(ciphertext, key)
	if err != nil {
		return m.failedVaultRestore(StatusUnexpected, ErrVaultData)
	}
	result := m.check(ctx, candidate)
	if result.Status != StatusAuthenticated {
		_ = candidate.Close()
		m.recordVaultCheck(result.Status)
		return result, nil
	}
	m.install(candidate, result.Status)
	return result, nil
}

func (m *SessionManager) failedVaultRestore(status CheckStatus, err error) (CheckResult, error) {
	m.recordVaultCheck(status)
	return CheckResult{Status: status}, err
}

func (m *SessionManager) recordVaultCheck(status CheckStatus) {
	m.mu.Lock()
	if !m.closed {
		m.lastCheck = status
		m.checkedAt = time.Now().UTC()
	}
	m.mu.Unlock()
}

func encryptCookieSession(session *SessionConfig, key []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, ErrVaultKey
	}
	mode, originHost, cookies, _, open := session.snapshot()
	if !open || mode != ModeImportedCookie || !validVaultOriginHost(originHost) || !validVaultCookies(cookies) {
		clearHTTPCookies(cookies)
		return nil, ErrVaultInput
	}
	defer clearHTTPCookies(cookies)

	payload := cookieVaultPayload{Version: int(cookieVaultVersion), OriginHost: originHost, Cookies: make([]cookieVaultEntry, 0, len(cookies))}
	for i := range cookies {
		payload.Cookies = append(payload.Cookies, cookieVaultEntry{Name: cookies[i].Name, Value: cookies[i].Value})
	}
	plain, err := json.Marshal(payload)
	clearVaultEntries(payload.Cookies)
	if err != nil || len(plain) == 0 || len(plain) > maxVaultPlaintextBytes {
		zeroBytes(plain)
		return nil, ErrVaultData
	}
	defer zeroBytes(plain)

	block, err := vaultBlock(key)
	if err != nil {
		return nil, ErrVaultKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrVaultData
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		zeroBytes(nonce)
		return nil, ErrVaultData
	}
	header := []byte(cookieVaultMagic + string([]byte{cookieVaultVersion}))
	sealed := gcm.Seal(nil, nonce, plain, []byte(cookieVaultAAD))
	result := make([]byte, 0, len(header)+len(nonce)+len(sealed))
	result = append(result, header...)
	result = append(result, nonce...)
	result = append(result, sealed...)
	zeroBytes(nonce)
	zeroBytes(sealed)
	if len(result) > maxVaultCiphertextSize {
		zeroBytes(result)
		return nil, ErrVaultData
	}
	return result, nil
}

func decryptCookieSession(ciphertext, key []byte) (*SessionConfig, error) {
	if len(key) != 32 || len(ciphertext) < cookieVaultHeaderSize+cookieVaultNonceSize+cookieVaultTagSize || len(ciphertext) > maxVaultCiphertextSize {
		return nil, ErrVaultData
	}
	if string(ciphertext[:len(cookieVaultMagic)]) != cookieVaultMagic || ciphertext[len(cookieVaultMagic)] != cookieVaultVersion {
		return nil, ErrVaultData
	}
	block, err := vaultBlock(key)
	if err != nil {
		return nil, ErrVaultData
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || gcm.NonceSize() != cookieVaultNonceSize || gcm.Overhead() != cookieVaultTagSize {
		return nil, ErrVaultData
	}
	nonceStart := cookieVaultHeaderSize
	sealedStart := nonceStart + gcm.NonceSize()
	plain, err := gcm.Open(nil, ciphertext[nonceStart:sealedStart], ciphertext[sealedStart:], []byte(cookieVaultAAD))
	if err != nil || len(plain) == 0 || len(plain) > maxVaultPlaintextBytes {
		zeroBytes(plain)
		return nil, ErrVaultData
	}
	defer zeroBytes(plain)
	return decodeVaultPayload(plain)
}

func decodeVaultPayload(plain []byte) (*SessionConfig, error) {
	var payload cookieVaultPayload
	decoder := json.NewDecoder(bytes.NewReader(plain))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		clearVaultEntries(payload.Cookies)
		return nil, ErrVaultData
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		clearVaultEntries(payload.Cookies)
		return nil, ErrVaultData
	}
	if payload.Version != int(cookieVaultVersion) || !validVaultOriginHost(payload.OriginHost) || !validVaultEntrySlice(payload.Cookies) {
		clearVaultEntries(payload.Cookies)
		return nil, ErrVaultData
	}

	canonical, err := json.Marshal(payload)
	if err != nil || !bytes.Equal(canonical, plain) {
		zeroBytes(canonical)
		clearVaultEntries(payload.Cookies)
		return nil, ErrVaultData
	}
	zeroBytes(canonical)

	cookies := make([]http.Cookie, len(payload.Cookies))
	for i := range payload.Cookies {
		cookies[i] = http.Cookie{Name: payload.Cookies[i].Name, Value: payload.Cookies[i].Value}
	}
	clearVaultEntries(payload.Cookies)
	return &SessionConfig{mode: ModeImportedCookie, originHost: payload.OriginHost, cookies: cookies}, nil
}

func validVaultOriginHost(host string) bool {
	if host == "" || len(host) > 253 || host != strings.ToLower(host) || strings.HasSuffix(host, ".") || !isJavDBHost(host) {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func validVaultCookies(cookies []http.Cookie) bool {
	if len(cookies) == 0 || len(cookies) > maxCookieCount {
		return false
	}
	entries := make([]cookieVaultEntry, len(cookies))
	for i := range cookies {
		entries[i] = cookieVaultEntry{Name: cookies[i].Name, Value: cookies[i].Value}
	}
	return validVaultEntrySlice(entries)
}

func validVaultEntrySlice(cookies []cookieVaultEntry) bool {
	if len(cookies) == 0 || len(cookies) > maxCookieCount {
		return false
	}
	seen := make(map[string]struct{}, len(cookies))
	total := 0
	for i := range cookies {
		entry := cookies[i]
		if !validCookieName(entry.Name) {
			return false
		}
		if _, ok := seen[entry.Name]; ok {
			return false
		}
		seen[entry.Name] = struct{}{}
		if len(entry.Value) > maxVaultCookieBytes-total-len(entry.Name) {
			return false
		}
		total += len(entry.Name) + len(entry.Value)
		for j := 0; j < len(entry.Value); j++ {
			if !validCookieOctet(entry.Value[j]) {
				return false
			}
		}
		cookie := http.Cookie{Name: entry.Name, Value: entry.Value}
		if err := cookie.Valid(); err != nil {
			return false
		}
	}
	return true
}

func vaultBlock(key []byte) (cipher.Block, error) {
	if len(key) != 32 {
		return nil, ErrVaultKey
	}
	keyCopy := append([]byte(nil), key...)
	defer zeroBytes(keyCopy)
	block, err := aes.NewCipher(keyCopy)
	if err != nil {
		return nil, ErrVaultKey
	}
	return block, nil
}

func clearHTTPCookies(cookies []http.Cookie) {
	for i := range cookies {
		cookies[i].Value = ""
		cookies[i].Name = ""
	}
}

func clearVaultEntries(cookies []cookieVaultEntry) {
	for i := range cookies {
		cookies[i].Value = ""
		cookies[i].Name = ""
	}
}

func zeroBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

func ctxErrIfSet(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
