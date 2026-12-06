package magnets

import (
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"testing/quick"
)

// TestPropertyNumberPatternMatchesHyphenOptionalForms turns the 2026-10-31
// magnet matcher regression (SSIS-001 vs SSIS001) into a property test.
func TestPropertyNumberPatternMatchesHyphenOptionalForms(t *testing.T) {
	prop := func(prefixSeed uint32, num uint16) bool {
		letters := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		pLen := 2 + int(prefixSeed%4)
		var b strings.Builder
		v := prefixSeed
		for i := 0; i < pLen; i++ {
			b.WriteByte(letters[v%26])
			v /= 26
		}
		prefix := b.String()
		digits := fmt.Sprintf("%03d", num%1000)
		code := prefix + "-" + digits
		matcher := queryPattern(code)

		// Must match hyphenated and unhyphenated forms in any case with boundaries.
		positive := []string{
			code,
			strings.ToLower(code),
			prefix + digits,
			strings.ToLower(prefix + digits),
			"[HD] " + prefix + digits + " 1080p.mp4",
			"(" + code + ") uncensored",
		}
		for _, title := range positive {
			if !matcher.matches(title) {
				return false
			}
		}

		// Must reject extended digits or attached alphanumeric prefix.
		negative := []string{
			code + "0",
			prefix + digits + "9",
			"X" + code,
			"9" + prefix + digits,
		}
		for _, title := range negative {
			if matcher.matches(title) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatalf("magnet number matcher property failed: %v", err)
	}
}

func TestPropertyBase32AndHexBTIHNormalizeIdentically(t *testing.T) {
	prop := func(raw [20]byte) bool {
		expectedHex := hex.EncodeToString(raw[:])
		upperHex := strings.ToUpper(expectedHex)
		upperB32 := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
		lowerB32 := strings.ToLower(upperB32)
		mixedB32 := upperB32[:16] + lowerB32[16:]

		for _, candidate := range []string{expectedHex, upperHex, upperB32, lowerB32, mixedB32} {
			got, ok := normalizeInfoHash(candidate)
			if !ok || got != expectedHex {
				return false
			}
			_, parsedHash, ok := parseMagnet("magnet:?xt=urn:btih:" + candidate + "&dn=ABP-123")
			if !ok || parsedHash != expectedHex {
				return false
			}
		}
		return true
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatalf("base32/hex BTIH normalization property failed: %v", err)
	}
}
