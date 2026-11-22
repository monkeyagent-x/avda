package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// NormalizeDirectoryConfig keeps configurations written by older AVDA
// versions usable while making ImportRoots the canonical representation.
func NormalizeDirectoryConfig(value DirectoryConfig) DirectoryConfig {
	roots := make([]string, 0, len(value.ImportRoots)+1)
	for _, root := range value.ImportRoots {
		root = strings.TrimSpace(root)
		if root != "" {
			roots = append(roots, filepath.Clean(root))
		}
	}
	if len(roots) == 0 && strings.TrimSpace(value.ImportRoot) != "" {
		roots = append(roots, filepath.Clean(strings.TrimSpace(value.ImportRoot)))
	}
	value.ImportRoots = roots
	value.ImportRoot = ""
	if len(roots) > 0 {
		value.ImportRoot = roots[0]
	}
	return value
}

// ImportRootID gives a configured import root a stable opaque identifier for
// browser routes and durable workflow candidates. It does not reveal the path.
func ImportRootID(root string) string {
	cleaned := filepath.Clean(strings.TrimSpace(root))
	sum := sha256.Sum256([]byte(cleaned))
	return "imp_" + hex.EncodeToString(sum[:8])
}

func ImportRootKey(root string) string { return "import:" + ImportRootID(root) }
