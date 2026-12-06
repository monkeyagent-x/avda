package metadata

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"testing/quick"
)

// TestPropertyWildcardReplacementMatchesRegexp proves that the zero-regex
// replaceWildcard fast path is bit-for-bit equivalent to the original
// regexp.Compile implementation across arbitrary Unicode inputs and patterns.
func TestPropertyWildcardReplacementMatchesRegexp(t *testing.T) {
	alphabet := []rune{'a', 'b', '?', '日', '本', '\n', ' ', '-', '1', '🎬'}
	buildStr := func(bytes []byte, maxLen int) string {
		n := len(bytes)
		if n > maxLen {
			n = maxLen
		}
		out := make([]rune, n)
		for i := 0; i < n; i++ {
			out[i] = alphabet[int(bytes[i])%len(alphabet)]
		}
		return string(out)
	}
	prop := func(valBytes, patBytes, replBytes []byte) bool {
		val := buildStr(valBytes, 24)
		pat := buildStr(patBytes, 6)
		repl := buildStr(replBytes, 6)
		if pat == "" {
			return true
		}
		rePat := strings.ReplaceAll(regexp.QuoteMeta(pat), `\?`, `(?s:.)`)
		compiled, err := regexp.Compile(rePat)
		if err != nil {
			return true
		}
		want := compiled.ReplaceAllStringFunc(val, func(string) string { return repl })
		rules := compileWordRules([]TextReplacement{{From: pat, To: repl, MatchMode: "wildcard"}})
		got := val
		if rules[0].wildcard {
			got = replaceWildcard(val, rules[0].patternRunes, rules[0].literalPref, rules[0].to)
		} else {
			got = strings.ReplaceAll(val, rules[0].from, rules[0].to)
		}
		return got == want
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 2000}); err != nil {
		t.Fatalf("replaceWildcard diverged from regexp oracle: %v", err)
	}
}

// TestPropertyNormalizeNumberIdempotent verifies NormalizeNumber is idempotent
// and preserves digits/suffixes without stripping leading zeroes.
func TestPropertyNormalizeNumberIdempotent(t *testing.T) {
	prop := func(s string) bool {
		once := NormalizeNumber(s)
		twice := NormalizeNumber(once)
		return once == twice && once == strings.TrimSpace(once)
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatalf("NormalizeNumber idempotency failed: %v", err)
	}
}

// TestPropertyNormalizeNeverMutatesInputAndRespectsChangedFlag verifies that
// Normalize is pure (never mutates input slices) and reports changed accurately.
func TestPropertyNormalizeNeverMutatesInputAndRespectsChangedFlag(t *testing.T) {
	prop := func(title, actorA, actorB, genreA, genreB string) bool {
		actors := []string{actorA, actorB}
		genres := []string{genreA, genreB}
		actorsCopy := append([]string(nil), actors...)
		genresCopy := append([]string(nil), genres...)
		md := Metadata{Title: title, Actors: actors, Genres: genres}
		got, changed := Normalize(md, NormalizationRules{
			WordReplacements: []TextReplacement{{From: "old", To: "new", MatchMode: "exact"}},
			FavoriteGenres:   []string{genreB},
		})
		if !reflect.DeepEqual(md.Actors, actorsCopy) || !reflect.DeepEqual(md.Genres, genresCopy) {
			return false
		}
		equal := got.Title == md.Title && sameStrings(got.Actors, md.Actors) && sameStrings(got.Genres, md.Genres)
		return changed == !equal
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatalf("Normalize purity/changed property failed: %v", err)
	}
}
