package files

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	outputTag      = regexp.MustCompile(`<([^<>]+)>`)
	multipartBlock = regexp.MustCompile(`(?s)<IF:MULTIPART>(.*?)</IF>`)
)

func normalizeOutputOptions(value OutputOptions) OutputOptions {
	if value.FolderTemplate == "" && value.FileTemplate == "" && value.NFOFilename == "" && value.CoverFilename == "" && value.PosterFilename == "" {
		return OutputOptions{
			FolderTemplate: "<ID>", FileTemplate: "<ID><IF:MULTIPART>-CD<PART></IF>",
			NFOFilename: "<ID>.nfo", CoverFilename: "<ID>-landscape", PosterFilename: "<ID>-poster",
			ScreenshotFormat: "<ID>-backdrop", MaxTitleLength: 100, MaxPathLength: 240,
			ActorSeparator: ", ", WriteNFO: true, DownloadCover: true,
			DownloadPoster: true, DownloadScreenshots: true, DownloadTimeoutSeconds: 15,
		}
	}
	if value.FolderTemplate == "" {
		value.FolderTemplate = "<ID>"
	}
	if value.FileTemplate == "" {
		value.FileTemplate = "<ID><IF:MULTIPART>-CD<PART></IF>"
	}
	if value.NFOFilename == "" {
		value.NFOFilename = "<ID>.nfo"
	}
	if value.CoverFilename == "" {
		value.CoverFilename = "<ID>-landscape"
	}
	if value.PosterFilename == "" {
		value.PosterFilename = "<ID>-poster"
	}
	if value.ScreenshotFormat == "" {
		value.ScreenshotFormat = "<ID>-backdrop"
	}
	if value.MaxTitleLength <= 0 {
		value.MaxTitleLength = 100
	}
	if value.MaxPathLength <= 0 {
		value.MaxPathLength = 240
	}
	if value.ActorSeparator == "" {
		value.ActorSeparator = ", "
	}
	if value.DownloadTimeoutSeconds <= 0 {
		value.DownloadTimeoutSeconds = 15
	}
	return value
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return strings.TrimSpace(string(runes[:limit]))
}

func renderOutputTemplate(template, identity, title, maker, releaseDate string, actors []string, separator string, part int, multipart bool) (string, error) {
	template = multipartBlock.ReplaceAllStringFunc(template, func(block string) string {
		if !multipart {
			return ""
		}
		match := multipartBlock.FindStringSubmatch(block)
		if len(match) > 1 {
			return match[1]
		}
		return ""
	})
	actorName := ""
	if len(actors) > 0 {
		actorName = actors[0]
	}
	if separator == "" {
		separator = ", "
	}
	values := map[string]string{
		"ID":          identity,
		"TITLE":       title,
		"STUDIO":      maker,
		"ACTRESS":     strings.Join(actors, separator),
		"ACTRESSES":   strings.Join(actors, separator),
		"ACTORNAME":   actorName,
		"RELEASEDATE": releaseDate,
		"YEAR":        yearFromDate(releaseDate),
		"PART":        strconv.Itoa(part),
		"PARTSUFFIX":  "",
	}
	var unknown string
	result := outputTag.ReplaceAllStringFunc(template, func(raw string) string {
		tag := strings.TrimSuffix(strings.TrimPrefix(raw, "<"), ">")
		if value, ok := values[tag]; ok {
			return value
		}
		if strings.HasPrefix(tag, "PART:") {
			width, err := strconv.Atoi(strings.TrimPrefix(tag, "PART:"))
			if err == nil && width >= 1 && width <= 8 {
				return fmt.Sprintf("%0*d", width, part)
			}
		}
		if strings.HasPrefix(tag, "RELEASEDATE:") {
			format := strings.TrimPrefix(tag, "RELEASEDATE:")
			if formatted, ok := formatReleaseDate(releaseDate, format); ok {
				return formatted
			}
		}
		if tag == "IF:MULTIPART" {
			unknown = "条件标签位置无效"
			return ""
		}
		unknown = "模板包含不支持的标签：" + raw
		return ""
	})
	if unknown != "" {
		return "", errors.New(unknown)
	}
	return strings.TrimSpace(result), nil
}

func yearFromDate(value string) string {
	if len(value) >= 4 {
		return value[:4]
	}
	return ""
}

func formatReleaseDate(value, pattern string) (string, bool) {
	parsed, err := time.Parse("2006-01-02", value)
	if err != nil {
		parsed, err = time.Parse("2006/01/02", value)
	}
	if err != nil {
		return value, false
	}
	layout := strings.NewReplacer("YYYY", "2006", "MM", "01", "DD", "02").Replace(pattern)
	return parsed.Format(layout), true
}

func allowedSidecarExtension(extension string, configured []string) bool {
	if len(configured) == 0 {
		configured = []string{".srt", ".ass", ".ssa", ".smi", ".vtt"}
	}
	extension = strings.ToLower(extension)
	for _, candidate := range configured {
		if extension == strings.ToLower(strings.TrimSpace(candidate)) {
			return true
		}
	}
	return false
}
