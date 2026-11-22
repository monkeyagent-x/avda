package files

import (
	"os"
	"strings"
	"unicode"

	"avda/internal/domain"
)

func resolveActorDirectoryName(actor string, rules []domain.ActorDirectoryAliasRule) string {
	name := strings.TrimSpace(actor)
	for _, rule := range rules {
		for _, alias := range rule.Aliases {
			if strings.EqualFold(name, strings.TrimSpace(alias)) {
				return strings.TrimSpace(rule.Canonical)
			}
		}
	}
	return name
}

func resolveActorFolderName(cfg Config, manualName, primary string, candidates []string, rules []domain.ActorDirectoryAliasRule) (string, bool) {
	if manual := strings.TrimSpace(manualName); manual != "" {
		return manual, false
	}
	names := make([]string, 0, len(candidates)+1)
	appendName := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		for _, existing := range names {
			if strings.EqualFold(existing, value) {
				return
			}
		}
		names = append(names, value)
	}
	appendName(primary)
	for _, candidate := range candidates {
		appendName(candidate)
	}
	if len(names) == 0 {
		return "_未知演员", false
	}
	canonicalNames := make([]string, 0)
	for _, name := range names {
		canonical := resolveActorDirectoryName(name, rules)
		if !strings.EqualFold(canonical, name) {
			appendNameUnique(&canonicalNames, canonical)
		}
	}
	if len(canonicalNames) == 1 {
		return canonicalNames[0], false
	}
	if len(canonicalNames) > 1 {
		return names[0], true
	}
	existingNames := existingActorDirectories(cfg, names)
	if len(existingNames) == 1 {
		return existingNames[0], false
	}
	if len(existingNames) > 1 {
		return names[0], true
	}
	for _, name := range names {
		if containsJapaneseKana(name) {
			return name, false
		}
	}
	return names[0], false
}

func appendNameUnique(values *[]string, value string) {
	for _, existing := range *values {
		if strings.EqualFold(existing, value) {
			return
		}
	}
	*values = append(*values, value)
}

func existingActorDirectories(cfg Config, candidates []string) []string {
	root, err := openMediaRoot(cfg, "library")
	if err != nil {
		return nil
	}
	defer root.Close()
	entries, err := root.ReadDir(-1)
	if err != nil {
		return nil
	}
	result := make([]string, 0)
	for _, candidate := range candidates {
		for _, entry := range entries {
			if !strings.EqualFold(entry.Name(), candidate) || !entry.IsDir() {
				continue
			}
			mode, _, statErr := mediaEntryInfo(root, entry.Name())
			if statErr == nil && mode.IsDir() && mode&os.ModeSymlink == 0 {
				appendNameUnique(&result, entry.Name())
			}
		}
	}
	return result
}

func containsJapaneseKana(value string) bool {
	for _, r := range value {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana) || r >= 0xFF66 && r <= 0xFF9D {
			return true
		}
	}
	return false
}
