package httpapi

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"avda/internal/domain"
	"avda/internal/files"
)

func (s *server) currentFileConfig() files.Config {
	cfg := s.opts.FileConfig
	value, err := s.store.DirectoryConfig()
	if err != nil || !value.Configured {
		value = s.store.ActiveDirectoryConfig()
	}
	if value.Configured {
		value = domain.NormalizeDirectoryConfig(value)
		cfg.ImportRoots = append([]string(nil), value.ImportRoots...)
		cfg.ImportRoot = value.ImportRoot
		cfg.LibraryRoot = value.LibraryRoot
	} else if len(cfg.ImportRoots) == 0 && strings.TrimSpace(cfg.ImportRoot) != "" {
		cfg.ImportRoots = []string{cfg.ImportRoot}
	}
	applyRuntimeFileSettings(&cfg, s.runtimeSettings())
	return cfg
}

func (s *server) currentDirectoryConfig() domain.DirectoryConfig {
	if persisted, err := s.store.DirectoryConfig(); err == nil && persisted.Configured {
		return domain.NormalizeDirectoryConfig(persisted)
	}
	value := s.store.ActiveDirectoryConfig()
	if value.Configured {
		return domain.NormalizeDirectoryConfig(value)
	}
	roots := append([]string(nil), s.opts.FileConfig.ImportRoots...)
	if len(roots) == 0 && strings.TrimSpace(s.opts.FileConfig.ImportRoot) != "" {
		roots = []string{s.opts.FileConfig.ImportRoot}
	}
	return domain.NormalizeDirectoryConfig(domain.DirectoryConfig{ImportRoots: roots, ImportRoot: s.opts.FileConfig.ImportRoot, LibraryRoot: s.opts.FileConfig.LibraryRoot, Configured: len(roots) > 0 || strings.TrimSpace(s.opts.FileConfig.LibraryRoot) != ""})
}

func validateDirectoryConfig(value domain.DirectoryConfig) error {
	value = domain.NormalizeDirectoryConfig(value)
	value.LibraryRoot = strings.TrimSpace(value.LibraryRoot)
	if len(value.ImportRoots) > 32 {
		return fmt.Errorf("最多配置 32 个导入目录")
	}
	if len(value.LibraryRoot) > 4096 {
		return fmt.Errorf("目录路径不能超过 4096 个字符")
	}
	paths := make([]struct{ label, path string }, 0, len(value.ImportRoots)+1)
	for index, root := range value.ImportRoots {
		if len(root) > 4096 {
			return fmt.Errorf("导入目录路径不能超过 4096 个字符")
		}
		paths = append(paths, struct{ label, path string }{fmt.Sprintf("导入目录 %d", index+1), root})
	}
	paths = append(paths, struct{ label, path string }{"媒体库目标目录", value.LibraryRoot})
	for _, entry := range paths {
		label, path := entry.label, entry.path
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%s必须使用绝对路径", label)
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("%s不可访问：%w", label, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s必须是已存在的目录", label)
		}
		dir, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("AVDA 服务进程无法读取%s：%w", label, err)
		}
		_, readErr := dir.Readdirnames(1)
		closeErr := dir.Close()
		if readErr != nil && readErr != io.EOF {
			return fmt.Errorf("AVDA 服务进程无法读取%s：%w", label, readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("无法检查%s：%w", label, closeErr)
		}
	}
	resolved := make([]string, 0, len(value.ImportRoots))
	resolvedLibrary := ""
	if value.LibraryRoot != "" {
		var err error
		resolvedLibrary, err = canonicalDirectoryPath(value.LibraryRoot)
		if err != nil {
			return fmt.Errorf("无法解析媒体库目标目录")
		}
	}
	for index, root := range value.ImportRoots {
		a, err := canonicalDirectoryPath(root)
		if err != nil {
			return fmt.Errorf("无法解析导入目录 %d", index+1)
		}
		for prior, existing := range resolved {
			if directoryPathsOverlap(a, existing) {
				return fmt.Errorf("导入目录 %d 与导入目录 %d 重叠", index+1, prior+1)
			}
		}
		if resolvedLibrary != "" && directoryPathsOverlap(a, resolvedLibrary) {
			return fmt.Errorf("导入目录 %d 与媒体库目标目录不能重叠", index+1)
		}
		resolved = append(resolved, a)
	}
	return nil
}

func canonicalDirectoryPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}

func directoryPathsOverlap(a, b string) bool {
	for _, pair := range [][2]string{{a, b}, {b, a}} {
		rel, err := filepath.Rel(pair[0], pair[1])
		if err == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
			return true
		}
	}
	return false
}
