package files

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"avda/internal/domain"
)

func configuredImportRoots(cfg Config) []string {
	if len(cfg.ImportRoots) > 0 {
		return cfg.ImportRoots
	}
	if strings.TrimSpace(cfg.ImportRoot) != "" {
		return []string{cfg.ImportRoot}
	}
	return nil
}

func configuredImportRoot(cfg Config, rootKey string) (string, error) {
	roots := configuredImportRoots(cfg)
	if len(roots) == 0 {
		return "", errors.New("导入目录尚未配置")
	}
	if rootKey == "" || rootKey == "import" {
		return roots[0], nil
	}
	for _, root := range roots {
		if domain.ImportRootKey(root) == rootKey {
			return root, nil
		}
	}
	return "", errors.New("所选导入目录未配置")
}

func ConfiguredImportRootKeys(cfg Config) []string {
	roots := configuredImportRoots(cfg)
	keys := make([]string, len(roots))
	for i, root := range roots {
		keys[i] = domain.ImportRootKey(root)
	}
	return keys
}

// ConfiguredMediaReference maps a server-side absolute path to one configured
// AVDA root and a safe root-relative path. It deliberately returns no absolute
// path, since Jellyfin paths may reveal private filesystem layout.
func ConfiguredMediaReference(cfg Config, mediaPath string) (rootKey, relativePath, pathKind string, ok bool) {
	mediaPath = strings.TrimSpace(mediaPath)
	if mediaPath == "" || !filepath.IsAbs(mediaPath) || strings.ContainsRune(mediaPath, 0) {
		return "", "", "", false
	}
	target, err := filepath.Abs(filepath.Clean(mediaPath))
	if err != nil {
		return "", "", "", false
	}
	if resolved, resolveErr := filepath.EvalSymlinks(target); resolveErr == nil {
		target = resolved
	}

	type candidateRoot struct{ key, path string }
	roots := make([]candidateRoot, 0, len(cfg.ImportRoots)+2)
	if strings.TrimSpace(cfg.LibraryRoot) != "" {
		roots = append(roots, candidateRoot{key: "library", path: cfg.LibraryRoot})
	}
	for index, root := range configuredImportRoots(cfg) {
		key := domain.ImportRootKey(root)
		if index == 0 && len(configuredImportRoots(cfg)) == 1 {
			// Keep the legacy alias accepted by existing workbench links.
			key = "import"
		}
		roots = append(roots, candidateRoot{key: key, path: root})
	}

	for _, candidate := range roots {
		root, rootErr := rootPath(candidate.path)
		if rootErr != nil {
			continue
		}
		relative, relErr := filepath.Rel(root, target)
		if relErr != nil || !safeRelative(filepath.ToSlash(relative)) {
			continue
		}
		kind := classify(filepath.Ext(relative))
		if kind == "unknown" {
			if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
				kind = "directory"
			} else {
				kind = "file"
			}
		} else if kind == "attachment" {
			kind = "nfo"
		}
		return candidate.key, filepath.ToSlash(relative), kind, true
	}
	return "", "", "", false
}
