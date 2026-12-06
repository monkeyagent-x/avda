package magnets

import (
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
