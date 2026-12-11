package store

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"avda/internal/domain"
	"avda/internal/metadata"
)

var processingTemplateTag = regexp.MustCompile(`<([^<>]+)>`)
var sidecarExtension = regexp.MustCompile(`^\.[A-Za-z0-9]{1,10}$`)

func DefaultProcessingSettings() domain.ProcessingSettings {
	return domain.ProcessingSettings{
		FolderTemplate:         "<ID>",
		FileTemplate:           "<ID><IF:MULTIPART>-CD<PART></IF>",
		NFOFilename:            "<ID>.nfo",
		CoverFilename:          "<ID>-landscape",
		PosterFilename:         "<ID>-poster",
		ScreenshotFormat:       "<ID>-backdrop",
		MaxTitleLength:         100,
		MaxPathLength:          240,
		MultiActorPolicy:       "separate",
		ConflictPolicy:         "skip",
		ActorSeparator:         ", ",
		IncludeSidecars:        false,
		SidecarExtensions:      []string{".srt", ".ass", ".ssa", ".smi", ".vtt"},
		WriteNFO:               true,
		DownloadCover:          true,
		DownloadPoster:         true,
		DownloadScreenshots:    true,
		DownloadTimeoutSeconds: 15,
		Normalization: metadata.NormalizationRules{
			WordReplacements:  []metadata.TextReplacement{},
			GenreReplacements: []metadata.GenreReplacement{},
			IgnoredGenres:     []string{},
			FavoriteGenres:    []string{},
		},
		FavoriteGenres:        []string{},
		ActorDirectoryAliases: []domain.ActorDirectoryAliasRule{},
	}
}

func NormalizeProcessingSettings(value domain.ProcessingSettings) domain.ProcessingSettings {
	defaults := DefaultProcessingSettings()
	if value.FolderTemplate == "" && value.FileTemplate == "" && value.NFOFilename == "" {
		return defaults
	}
	if value.FolderTemplate == "" {
		value.FolderTemplate = defaults.FolderTemplate
	}
	if value.FileTemplate == "" {
		value.FileTemplate = defaults.FileTemplate
	}
	embyDirectory := domain.IsEmbyDirectoryOutput(value.NFOFilename, value.PosterFilename, value.CoverFilename)
	if value.NFOFilename == "" {
		value.NFOFilename = defaults.NFOFilename
	} else if value.NFOFilename == "movie.nfo" && !embyDirectory {
		// `movie.nfo` was the previous built-in default. Migrate that legacy
		// default to the normalized identity name; explicit custom templates stay.
		value.NFOFilename = defaults.NFOFilename
	}
	if value.CoverFilename == "" {
		value.CoverFilename = defaults.CoverFilename
	} else if value.CoverFilename == "cover" {
		value.CoverFilename = defaults.CoverFilename
	}
	if value.PosterFilename == "" {
		value.PosterFilename = defaults.PosterFilename
	} else if value.PosterFilename == "poster" && !embyDirectory {
		value.PosterFilename = defaults.PosterFilename
	}
	if value.ScreenshotFormat == "" {
		value.ScreenshotFormat = defaults.ScreenshotFormat
	} else if value.ScreenshotFormat == "backdrop-<INDEX>" {
		value.ScreenshotFormat = defaults.ScreenshotFormat
	}
	if value.MaxTitleLength == 0 {
		value.MaxTitleLength = defaults.MaxTitleLength
	}
	if value.MaxPathLength == 0 {
		value.MaxPathLength = defaults.MaxPathLength
	}
	if value.MultiActorPolicy == "" {
		value.MultiActorPolicy = defaults.MultiActorPolicy
	}
	if value.ConflictPolicy == "" {
		value.ConflictPolicy = defaults.ConflictPolicy
	}
	if value.ActorSeparator == "" {
		value.ActorSeparator = defaults.ActorSeparator
	}
	if len(value.SidecarExtensions) == 0 {
		value.SidecarExtensions = defaults.SidecarExtensions
	}
	if value.DownloadTimeoutSeconds == 0 {
		value.DownloadTimeoutSeconds = defaults.DownloadTimeoutSeconds
	}
	if value.FavoriteGenres == nil {
		value.FavoriteGenres = []string{}
	}
	if value.ActorDirectoryAliases == nil {
		value.ActorDirectoryAliases = []domain.ActorDirectoryAliasRule{}
	}
	for index := range value.ActorDirectoryAliases {
		if value.ActorDirectoryAliases[index].Aliases == nil {
			value.ActorDirectoryAliases[index].Aliases = []string{}
		}
	}
	if value.Normalization.WordReplacements == nil {
		value.Normalization.WordReplacements = []metadata.TextReplacement{}
	}
	if value.Normalization.GenreReplacements == nil {
		value.Normalization.GenreReplacements = []metadata.GenreReplacement{}
	}
	if value.Normalization.IgnoredGenres == nil {
		value.Normalization.IgnoredGenres = []string{}
	}
	value.Normalization.FavoriteGenres = append([]string(nil), value.FavoriteGenres...)
	return value
}

func DefaultRuntimeSettings() domain.RuntimeSettings {
	return domain.RuntimeSettings{FileMode: "0644", DirectoryMode: "0755"}
}

func NormalizeRuntimeSettings(value domain.RuntimeSettings) domain.RuntimeSettings {
	defaults := DefaultRuntimeSettings()
	if value.FileMode == "" {
		value.FileMode = defaults.FileMode
	}
	if value.DirectoryMode == "" {
		value.DirectoryMode = defaults.DirectoryMode
	}
	return value
}

func ValidateRuntimeSettings(value domain.RuntimeSettings) error {
	value = NormalizeRuntimeSettings(value)
	for _, item := range []struct {
		name string
		mode string
	}{
		{name: "文件权限", mode: value.FileMode},
		{name: "目录权限", mode: value.DirectoryMode},
	} {
		mode, err := strconv.ParseUint(item.mode, 8, 12)
		if err != nil || mode == 0 || mode > 0777 {
			return errors.New(item.name + "必须是 0001 到 0777 的八进制权限值")
		}
		if item.name == "文件权限" && mode&0400 == 0 {
			return errors.New("文件权限必须保留所有者读取权限")
		}
		if item.name == "目录权限" && mode&0700 != 0700 {
			return errors.New("目录权限必须保留所有者读、写和执行权限")
		}
	}
	for _, item := range []*int{value.UID, value.GID} {
		if item != nil && (*item < 0 || uint64(*item) > 4294967294) {
			return errors.New("文件所有者 UID/GID 必须为空或 0 到 4294967294 之间")
		}
	}
	return nil
}

func DefaultDatabaseMaintenanceSettings() domain.DatabaseMaintenanceSettings {
	return domain.DatabaseMaintenanceSettings{AutomaticCleanupEnabled: true, AutomaticCompactionEnabled: true, RetentionDays: 180}
}

func NormalizeDatabaseMaintenanceSettings(value domain.DatabaseMaintenanceSettings) domain.DatabaseMaintenanceSettings {
	defaults := DefaultDatabaseMaintenanceSettings()
	if value.RetentionDays == 0 {
		value.RetentionDays = defaults.RetentionDays
	}
	return value
}

func ValidateDatabaseMaintenanceSettings(value domain.DatabaseMaintenanceSettings) error {
	value = NormalizeDatabaseMaintenanceSettings(value)
	if value.RetentionDays < 30 || value.RetentionDays > 3650 {
		return errors.New("历史保留天数必须在 30 到 3650 天之间")
	}
	return nil
}

func DefaultImageCacheSettings() domain.ImageCacheSettings {
	return domain.ImageCacheSettings{MemoryEnabled: true, DiskEnabled: true, MemoryMaxMiB: 256, DiskMaxGiB: 2,
		RefreshMinutes: 1440, MemoryIdleMinutes: 60, DiskIdleDays: 30, ConcurrentFetches: 8, StaleOnError: true}
}

func NormalizeImageCacheSettings(value domain.ImageCacheSettings) domain.ImageCacheSettings {
	d := DefaultImageCacheSettings()
	if value.MemoryMaxMiB == 0 {
		value.MemoryMaxMiB = d.MemoryMaxMiB
	}
	if value.DiskMaxGiB == 0 {
		value.DiskMaxGiB = d.DiskMaxGiB
	}
	if value.RefreshMinutes == 0 {
		value.RefreshMinutes = d.RefreshMinutes
	}
	if value.MemoryIdleMinutes == 0 {
		value.MemoryIdleMinutes = d.MemoryIdleMinutes
	}
	if value.DiskIdleDays == 0 {
		value.DiskIdleDays = d.DiskIdleDays
	}
	if value.ConcurrentFetches == 0 {
		value.ConcurrentFetches = d.ConcurrentFetches
	}
	return value
}

func ValidateImageCacheSettings(value domain.ImageCacheSettings) error {
	value = NormalizeImageCacheSettings(value)
	if value.MemoryMaxMiB < 32 || value.MemoryMaxMiB > 4096 {
		return errors.New("图片内存缓存上限必须在 32 到 4096 MiB 之间")
	}
	if value.DiskMaxGiB < 1 || value.DiskMaxGiB > 100 {
		return errors.New("图片磁盘缓存上限必须在 1 到 100 GiB 之间")
	}
	if value.RefreshMinutes < 5 || value.RefreshMinutes > 10080 {
		return errors.New("图片刷新间隔必须在 5 到 10080 分钟之间")
	}
	if value.MemoryIdleMinutes < 5 || value.MemoryIdleMinutes > 10080 {
		return errors.New("内存闲置回收时间必须在 5 到 10080 分钟之间")
	}
	if value.DiskIdleDays < 1 || value.DiskIdleDays > 3650 {
		return errors.New("磁盘闲置回收时间必须在 1 到 3650 天之间")
	}
	if value.ConcurrentFetches < 1 || value.ConcurrentFetches > 32 {
		return errors.New("图片并发请求数必须在 1 到 32 之间")
	}
	return nil
}

func ValidateProcessingSettings(value domain.ProcessingSettings) error {
	value = NormalizeProcessingSettings(value)
	for name, template := range map[string]string{"文件夹模板": value.FolderTemplate, "文件名模板": value.FileTemplate, "截图命名模板": value.ScreenshotFormat} {
		if len(template) > 512 || strings.ContainsRune(template, 0) || !validOutputTemplate(template, name == "截图命名模板") {
			return errors.New(name + "无效")
		}
	}
	if !safeNFOFilenameTemplate(value.NFOFilename) || !safeImageFilenameTemplate(value.CoverFilename, false) || !safeImageFilenameTemplate(value.PosterFilename, false) || !safeImageFilenameTemplate(value.ScreenshotFormat, true) {
		return errors.New("媒体文件输出名称无效")
	}
	if value.MaxTitleLength < 20 || value.MaxTitleLength > 300 || value.MaxPathLength < 80 || value.MaxPathLength > 512 {
		return errors.New("标题长度或路径长度超出可配置范围")
	}
	if value.MultiActorPolicy != "separate" && value.MultiActorPolicy != "first" && value.MultiActorPolicy != "group" {
		return errors.New("多人演员目录策略无效")
	}
	if value.ConflictPolicy != "skip" && value.ConflictPolicy != "overwrite" {
		return errors.New("目标冲突处理方式无效")
	}
	if len(value.ActorSeparator) > 20 || strings.ContainsAny(value.ActorSeparator, "/\\\x00") {
		return errors.New("演员分隔符无效")
	}
	if value.DownloadTimeoutSeconds < 1 || value.DownloadTimeoutSeconds > 300 {
		return errors.New("媒体下载超时必须在 1 到 300 秒之间")
	}
	if len(value.SidecarExtensions) > 50 {
		return errors.New("字幕扩展名数量超过上限")
	}
	seenExt := map[string]bool{}
	for _, extension := range value.SidecarExtensions {
		extension = strings.ToLower(strings.TrimSpace(extension))
		if !sidecarExtension.MatchString(extension) || seenExt[extension] {
			return errors.New("字幕扩展名格式无效或重复")
		}
		seenExt[extension] = true
	}
	if len(value.Normalization.WordReplacements) > 500 || len(value.Normalization.GenreReplacements) > 300 || len(value.Normalization.IgnoredGenres) > 300 || len(value.FavoriteGenres) > 300 {
		return errors.New("规范化规则数量超过上限")
	}
	seenWords := map[string]bool{}
	for _, rule := range value.Normalization.WordReplacements {
		if strings.TrimSpace(rule.From) == "" || len(rule.From) > 256 || len(rule.To) > 256 || strings.ContainsRune(rule.From+rule.To, 0) || (rule.MatchMode != "exact" && rule.MatchMode != "wildcard") {
			return errors.New("词语替换规则无效")
		}
		key := rule.MatchMode + "\x00" + rule.From
		if seenWords[key] {
			return errors.New("词语替换规则重复")
		}
		seenWords[key] = true
	}
	seenGenres := map[string]bool{}
	for _, rule := range value.Normalization.GenreReplacements {
		key := strings.ToLower(strings.TrimSpace(rule.From))
		if key == "" || len(key) > 128 || len(rule.To) > 128 || strings.ContainsRune(rule.From+rule.To, 0) || seenGenres[key] {
			return errors.New("类型替换规则无效或重复")
		}
		seenGenres[key] = true
	}
	for _, list := range [][]string{value.Normalization.IgnoredGenres, value.FavoriteGenres} {
		seen := map[string]bool{}
		for _, item := range list {
			key := strings.ToLower(strings.TrimSpace(item))
			if key == "" || len(key) > 128 || strings.ContainsRune(key, 0) || seen[key] {
				return errors.New("类型列表包含无效或重复项目")
			}
			seen[key] = true
		}
	}
	if len(value.ActorDirectoryAliases) > 500 {
		return errors.New("演员目录别名规则数量超过上限")
	}
	seenActorNames := map[string]string{}
	seenActorCanonicals := map[string]bool{}
	for _, rule := range value.ActorDirectoryAliases {
		canonical := strings.TrimSpace(rule.Canonical)
		if !validActorDirectoryName(canonical) || len(rule.Aliases) > 100 {
			return errors.New("演员目录规范名称或别名数量无效")
		}
		canonicalKey := strings.ToLower(canonical)
		if seenActorCanonicals[canonicalKey] {
			return errors.New("演员目录规范名称重复")
		}
		seenActorCanonicals[canonicalKey] = true
		if previous, exists := seenActorNames[canonicalKey]; exists && previous != canonicalKey {
			return errors.New("演员目录规范名称已作为其他规则的别名")
		}
		seenActorNames[canonicalKey] = canonicalKey
		for _, alias := range rule.Aliases {
			alias = strings.TrimSpace(alias)
			if !validActorDirectoryName(alias) || strings.EqualFold(alias, canonical) {
				return errors.New("演员目录别名无效")
			}
			key := strings.ToLower(alias)
			if previous, exists := seenActorNames[key]; exists && previous != canonicalKey {
				return errors.New("演员目录别名已指向其他规范名称")
			}
			seenActorNames[key] = canonicalKey
		}
	}
	return nil
}

func validActorDirectoryName(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 255 && value != "." && value != ".." &&
		!strings.ContainsAny(value, "/\\\x00") && !strings.ContainsRune(value, ':')
}

func validOutputTemplate(value string, screenshot bool) bool {
	allowed := map[string]bool{
		"ID": true, "TITLE": true, "STUDIO": true, "ACTRESS": true, "ACTRESSES": true,
		"ACTORNAME": true, "RELEASEDATE": true, "YEAR": true, "PART": true,
		"PARTSUFFIX": true, "IF:MULTIPART": !screenshot, "/IF": !screenshot,
		"INDEX": screenshot, "INDEX:2": screenshot,
	}
	for i := 1; i <= 8; i++ {
		allowed["PART:"+string(rune('0'+i))] = !screenshot
	}
	for _, tag := range processingTemplateTag.FindAllStringSubmatch(value, -1) {
		if len(tag) < 2 {
			return false
		}
		if allowed[tag[1]] {
			continue
		}
		if strings.HasPrefix(tag[1], "RELEASEDATE:") && !screenshot && validDateTemplate(strings.TrimPrefix(tag[1], "RELEASEDATE:")) {
			continue
		}
		return false
	}
	return true
}

func validDateTemplate(value string) bool {
	if value == "" || len(value) > 32 {
		return false
	}
	for _, char := range value {
		if char != 'Y' && char != 'M' && char != 'D' && char != '-' && char != '_' && char != '.' && char != ' ' {
			return false
		}
	}
	return true
}

func safeOutputFilename(value, suffix string) bool {
	if value == "" || len(value) > 128 || strings.ContainsAny(value, "/\\\x00") || value == "." || value == ".." {
		return false
	}
	return suffix == "" || strings.HasSuffix(strings.ToLower(value), suffix)
}

func safeImageFilenameTemplate(value string, allowIndex bool) bool {
	if value == "" || len(value) > 128 || strings.ContainsAny(value, "/\\\x00") || value == "." || value == ".." {
		return false
	}
	hasToken := strings.Contains(value, "<ID>")
	value = strings.ReplaceAll(value, "<ID>", "")
	if allowIndex {
		hasToken = hasToken || strings.Contains(value, "<INDEX>") || strings.Contains(value, "<INDEX:2>")
		value = strings.ReplaceAll(value, "<INDEX>", "")
		value = strings.ReplaceAll(value, "<INDEX:2>", "")
	}
	return !strings.ContainsAny(value, "<>") && (value != "" || hasToken) && value != "." && value != ".."
}

func safeNFOFilenameTemplate(value string) bool {
	if !safeOutputFilename(value, ".nfo") {
		return false
	}
	return !strings.ContainsAny(strings.ReplaceAll(value, "<ID>", ""), "<>")
}
