package files

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"
	"unicode/utf8"
)

// TestPropertyComponentInvariants verifies the formal postconditions of
// component(s) over arbitrary UTF-8 strings, including the counterexamples
// discovered during invariant auditing (trailing dot/space after truncation
// and 4-byte emoji exceeding POSIX NAME_MAX=255 bytes).
func TestPropertyComponentInvariants(t *testing.T) {
	check := func(s string) bool {
		out := component(s)
		if out == "" || out == "." || out == ".." {
			return false
		}
		if !utf8.ValidString(out) {
			return false
		}
		if !safeRelative(out) || filepath.Base(out) != out {
			return false
		}
		if strings.HasPrefix(out, ".") || strings.HasSuffix(out, ".") {
			return false
		}
		if strings.HasPrefix(out, " ") || strings.HasSuffix(out, " ") {
			return false
		}
		if len([]rune(out)) > 80 || len(out) > 240 {
			return false
		}
		if strings.Contains(out, "..") {
			return false
		}
		// Idempotency: applying component twice must be a fixed point.
		if component(out) != out {
			return false
		}
		return true
	}

	// Explicit regression checks for concrete counterexamples.
	regressions := []string{
		"",
		".",
		"..",
		"...",
		"   ...   ",
		strings.Repeat("a", 79) + ".b",
		strings.Repeat("a", 79) + " b",
		strings.Repeat("a", 78) + ". .b",
		strings.Repeat("🎬", 80),
		strings.Repeat("あ", 80),
		"foo/../bar/baz:qux*?\"<>|\x00\x01",
		string([]byte{0xff, 0xfe, 'a', 'b'}),
	}
	for _, tc := range regressions {
		if !check(tc) {
			t.Fatalf("component(%q) = %q violated postconditions", tc, component(tc))
		}
	}

	if err := quick.Check(check, &quick.Config{MaxCount: 2000}); err != nil {
		t.Fatalf("component property failed: %v", err)
	}
}

// TestPropertySafeRelativeAndRootsOverlap verifies path confinement and
// root overlap symmetry/anti-prefix-collision invariants.
func TestPropertySafeRelativeAndRootsOverlap(t *testing.T) {
	// Any traversal, absolute path, NUL byte, or backslash must be rejected.
	rejectTraversal := func(prefix, suffix string) bool {
		bad := []string{
			"/" + prefix,
			prefix + "/../" + suffix,
			"../" + suffix,
			prefix + "\\x" + suffix,
			prefix + "\x00" + suffix,
			prefix + "//" + suffix,
		}
		for _, p := range bad {
			if safeRelative(p) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(rejectTraversal, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatalf("safeRelative traversal rejection failed: %v", err)
	}

	// rootsOverlap must be reflexive, symmetric, and never false-positive on
	// sibling prefix names such as /mnt/porn vs /mnt/porn2.
	overlapProp := func(a, b string) bool {
		ca := "/" + component(a)
		cb := "/" + component(b)
		if !rootsOverlap(ca, ca) {
			return false
		}
		if rootsOverlap(ca, cb) != rootsOverlap(cb, ca) {
			return false
		}
		sibling := ca + "2"
		if rootsOverlap(ca, sibling) {
			return false
		}
		child := filepath.Join(ca, component(b))
		if !rootsOverlap(ca, child) || !rootsOverlap(child, ca) {
			return false
		}
		return true
	}
	if err := quick.Check(overlapProp, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatalf("rootsOverlap property failed: %v", err)
	}
}

// TestPropertySTRMTargetValidation turns the P3 Phase 3 STRM security bug into
// a property test: only explicit HTTP(S) URLs with host and without control
// characters are accepted; all other schemes are rejected locally.
func TestPropertySTRMTargetValidation(t *testing.T) {
	badSchemes := []string{"file", "ftp", "smb", "javascript", "data", "gopher", "ssh", "rtsp"}
	prop := func(rawHost, rawPath string) bool {
		host := component(rawHost)
		path := component(rawPath)
		for _, scheme := range badSchemes {
			if _, ok := validateSTRMTarget(scheme + "://" + host + "/" + path); ok {
				return false
			}
		}
		// Control chars or empty host must always fail.
		if _, ok := validateSTRMTarget("https:///no-host"); ok {
			return false
		}
		if _, ok := validateSTRMTarget("http://example.com/\x00bad"); ok {
			return false
		}
		// Valid HTTP(S) URL must be accepted.
		if target, ok := validateSTRMTarget("https://example.com/" + path); !ok || target == "" {
			return false
		}
		return true
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatalf("validateSTRMTarget property failed: %v", err)
	}
}

// TestPropertyUnknownVariantAndConfirmedSidecars turns the P3 Phase 2 & Phase 4
// bugs into a property test: UnknownVariantAction="preserve" retains unknown
// suffixes while "drop" strips only unknown suffixes, and conflicting manual
// sidecar ownership always produces a blocker.
func TestPropertyUnknownVariantAndConfirmedSidecars(t *testing.T) {
	importRoot := t.TempDir()
	libraryRoot := t.TempDir()
	dir := filepath.Join(importRoot, "batch")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SNOS-315-CUSTOM.mp4", "SNOS-315-CD2.mp4", "loose.zh.srt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{ImportRoot: importRoot, LibraryRoot: libraryRoot}
	ctx := context.Background()

	// Preserve vs drop unknown suffix (-CUSTOM).
	preservePlan, err := Build(ctx, cfg, Request{
		SourcePath:           "batch/SNOS-315-CUSTOM.mp4",
		Identity:             "SNOS-315",
		DirectoryLayout:      "identity",
		UnknownVariantAction: "preserve",
	})
	if err != nil {
		t.Fatalf("preserve build failed: %v", err)
	}
	dropPlan, err := Build(ctx, cfg, Request{
		SourcePath:           "batch/SNOS-315-CUSTOM.mp4",
		Identity:             "SNOS-315",
		DirectoryLayout:      "identity",
		UnknownVariantAction: "drop",
	})
	if err != nil {
		t.Fatalf("drop build failed: %v", err)
	}
	findVideoTarget := func(p Plan) string {
		for _, e := range p.Entries {
			if e.Kind == "video" {
				return e.Target
			}
		}
		return ""
	}
	if target := findVideoTarget(preservePlan); !strings.Contains(target, "-CUSTOM") {
		t.Fatalf("preserve plan did not retain -CUSTOM suffix: %+v", preservePlan.Entries)
	}
	if target := findVideoTarget(dropPlan); target == "" || strings.Contains(target, "-CUSTOM") {
		t.Fatalf("drop plan did not remove -CUSTOM suffix: %+v", dropPlan.Entries)
	}

	// Conflicting manual sidecar ownership must always block the plan.
	conflictPlan, err := Build(ctx, cfg, Request{
		SourcePath:      "batch",
		Identity:        "SNOS-315",
		DirectoryLayout: "identity",
		IncludeSidecars: true,
		ConfirmedSidecars: []ConfirmedSidecar{
			{Path: "batch/loose.zh.srt", VideoPath: "batch/SNOS-315-U.mp4"},
			{Path: "batch/loose.zh.srt", VideoPath: "batch/SNOS-315-CD2.mp4"},
		},
	})
	if err != nil {
		t.Fatalf("conflict build failed: %v", err)
	}
	if len(conflictPlan.Blockers) == 0 {
		t.Fatal("expected blocker for conflicting manual sidecar ownership")
	}
}
