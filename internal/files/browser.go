package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"avda/internal/metadata"
	"golang.org/x/sys/unix"
)

const (
	maxMediaDirectoryEntries = 500
	maxNFOBytes              = 1 << 20
	maxSTRMBytes             = 64 << 10
)

var (
	ErrMediaRootInvalid        = errors.New("invalid media root")
	ErrMediaRootUnavailable    = errors.New("media root unavailable")
	ErrMediaPathInvalid        = errors.New("invalid media path")
	ErrMediaEntryNotFound      = errors.New("media entry not found")
	ErrMediaPreviewUnsupported = errors.New("media preview unsupported")
	ErrMediaPreviewTooLarge    = errors.New("media preview too large")
	ErrMediaTextInvalid        = errors.New("media text is not valid UTF-8")
	ErrRemoteImageUnavailable  = errors.New("remote image preview unavailable")
)

type MediaDirectoryEntry struct {
	Name        string         `json:"name"`
	Path        string         `json:"path"`
	Kind        string         `json:"kind"`
	Size        int64          `json:"size"`
	Previewable bool           `json:"previewable,omitempty"`
	Identity    *MediaIdentity `json:"identity,omitempty"`
}

type MediaDirectoryListing struct {
	Root      string                `json:"root"`
	Path      string                `json:"path"`
	Entries   []MediaDirectoryEntry `json:"entries"`
	Truncated bool                  `json:"truncated"`
}

type MediaPreview struct {
	Data        []byte
	ContentType string
}

func configuredMediaRoot(cfg Config, root string) (string, error) {
	configured := ""
	switch root {
	case "import":
		configured, _ = configuredImportRoot(cfg, root)
	case "library":
		configured = cfg.LibraryRoot
	default:
		if !strings.HasPrefix(root, "import:") {
			return "", ErrMediaRootInvalid
		}
		var err error
		configured, err = configuredImportRoot(cfg, root)
		if err != nil {
			return "", ErrMediaRootUnavailable
		}
	}
	if strings.TrimSpace(configured) == "" {
		return "", ErrMediaRootUnavailable
	}
	resolved, err := rootPath(configured)
	if err != nil {
		return "", ErrMediaRootUnavailable
	}
	return resolved, nil
}

func openMediaRoot(cfg Config, root string) (*os.File, error) {
	resolved, err := configuredMediaRoot(cfg, root)
	if err != nil {
		return nil, err
	}
	f, err := openRoot(resolved)
	if err != nil {
		return nil, ErrMediaRootUnavailable
	}
	return f, nil
}

func normalizeMediaPath(relative string) (string, error) {
	if relative == "" || relative == "." {
		return ".", nil
	}
	if !safeRelative(relative) {
		return "", ErrMediaPathInvalid
	}
	return relative, nil
}

// BrowseMediaDirectory lists one level inside one of the configured media roots.
// Paths remain root-relative; symlinks and AVDA's private staging files are omitted.
func BrowseMediaDirectory(cfg Config, root, relative string) (MediaDirectoryListing, error) {
	var listing MediaDirectoryListing
	normalized, err := normalizeMediaPath(relative)
	if err != nil {
		return listing, err
	}
	rootFile, err := openMediaRoot(cfg, root)
	if err != nil {
		return listing, err
	}
	defer rootFile.Close()
	dir, err := openBeneath(rootFile, normalized, true)
	if err != nil {
		if os.IsNotExist(err) {
			return listing, ErrMediaEntryNotFound
		}
		if normalized != "." && !safeRelative(normalized) {
			return listing, ErrMediaPathInvalid
		}
		return listing, ErrMediaEntryNotFound
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !info.IsDir() {
		return listing, ErrMediaEntryNotFound
	}
	entries, err := dir.ReadDir(maxMediaDirectoryEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return listing, ErrMediaEntryNotFound
	}
	truncated := len(entries) > maxMediaDirectoryEntries
	if truncated {
		entries = entries[:maxMediaDirectoryEntries]
	}
	sort.Slice(entries, func(i, j int) bool {
		leftDir, rightDir := entries[i].IsDir(), entries[j].IsDir()
		if leftDir != rightDir {
			return leftDir
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})

	listing = MediaDirectoryListing{Root: root, Path: relative, Entries: make([]MediaDirectoryEntry, 0, len(entries)), Truncated: truncated}
	for _, entry := range entries {
		name := entry.Name()
		if name == ".avda-stage" || strings.HasPrefix(name, ".avda-stage-") || name == ".avda-receipt.json" || strings.HasPrefix(name, ".avda-receipt-") || name == ".avda-stage-owner.json" {
			continue
		}
		mode, size, infoErr := mediaEntryInfo(dir, name)
		if infoErr != nil || mode&os.ModeSymlink != 0 {
			continue
		}
		kind := "file"
		if mode.IsDir() {
			kind = "directory"
		} else if !mode.IsRegular() {
			continue
		} else {
			ext := strings.ToLower(filepath.Ext(name))
			if ext == ".strm" {
				// STRM files are references, not media payloads. List their names only;
				// never open them or follow their target URL from the browser.
				kind = "strm"
			} else {
				switch classify(ext) {
				case "image":
					kind = "image"
				case "attachment":
					if strings.EqualFold(filepath.Ext(name), ".nfo") {
						kind = "nfo"
					}
				case "video":
					kind = "video"
				case "subtitle":
					kind = "subtitle"
				}
			}
		}
		child := name
		if relative != "" && relative != "." {
			child = path.Join(relative, name)
		}
		previewable := kind == "image" && size >= 0 && size <= maxImageBytes || kind == "nfo" && size >= 0 && size <= maxNFOBytes || kind == "strm" && size >= 0 && size <= maxSTRMBytes
		var identity *MediaIdentity
		parsedIdentity := ParseMediaIdentity(name)
		if parsedIdentity.Number != "" || len(parsedIdentity.Variants) > 0 {
			identity = &parsedIdentity
		}
		listing.Entries = append(listing.Entries, MediaDirectoryEntry{
			Name:        name,
			Path:        child,
			Kind:        kind,
			Size:        size,
			Previewable: previewable,
			Identity:    identity,
		})
	}
	return listing, nil
}

func mediaEntryInfo(dir *os.File, name string) (os.FileMode, int64, error) {
	var stat unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, 0, err
	}
	mode := os.FileMode(stat.Mode & 0o777)
	switch stat.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		mode |= os.ModeDir
	case unix.S_IFREG:
	case unix.S_IFLNK:
		mode |= os.ModeSymlink
	default:
		mode |= os.ModeDevice
	}
	return mode, stat.Size, nil
}

func ReadMediaImage(cfg Config, root, relative string) (MediaPreview, error) {
	var preview MediaPreview
	normalized, err := normalizeMediaPath(relative)
	if err != nil {
		return preview, err
	}
	if normalized == "." || !isImageExtension(filepath.Ext(normalized)) {
		return preview, ErrMediaPreviewUnsupported
	}
	rootFile, err := openMediaRoot(cfg, root)
	if err != nil {
		return preview, err
	}
	defer rootFile.Close()
	file, err := openBeneath(rootFile, normalized, false)
	if err != nil {
		return preview, ErrMediaEntryNotFound
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return preview, ErrMediaEntryNotFound
	}
	if info.Size() > maxImageBytes {
		return preview, ErrMediaPreviewTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil {
		return preview, ErrMediaEntryNotFound
	}
	if int64(len(data)) > maxImageBytes {
		return preview, ErrMediaPreviewTooLarge
	}
	format, _ := sniffImage(data)
	if format == "" {
		return preview, ErrMediaPreviewUnsupported
	}
	return MediaPreview{Data: data, ContentType: "image/" + format}, nil
}

func ReadMediaNFO(cfg Config, root, relative string) (string, error) {
	normalized, err := normalizeMediaPath(relative)
	if err != nil {
		return "", err
	}
	if normalized == "." || !strings.EqualFold(filepath.Ext(normalized), ".nfo") {
		return "", ErrMediaPreviewUnsupported
	}
	rootFile, err := openMediaRoot(cfg, root)
	if err != nil {
		return "", err
	}
	defer rootFile.Close()
	return readMediaNFO(rootFile, normalized)
}

func readMediaNFO(rootFile *os.File, normalized string) (string, error) {
	file, err := openBeneath(rootFile, normalized, false)
	if err != nil {
		return "", ErrMediaEntryNotFound
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", ErrMediaEntryNotFound
	}
	if info.Size() > maxNFOBytes {
		return "", ErrMediaPreviewTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, maxNFOBytes+1))
	if err != nil {
		return "", ErrMediaEntryNotFound
	}
	if int64(len(data)) > maxNFOBytes {
		return "", ErrMediaPreviewTooLarge
	}
	if !utf8.Valid(data) {
		return "", ErrMediaTextInvalid
	}
	return string(data), nil
}

// ReadSTRMReference reads a small local STRM file and validates its first
// non-empty, non-comment line. The target is returned as data only; this
// function never makes a request to the referenced host.
func ReadSTRMReference(cfg Config, root, relative string) (STRMReference, error) {
	var result STRMReference
	normalized, err := normalizeMediaPath(relative)
	if err != nil {
		return result, err
	}
	if normalized == "." || !strings.EqualFold(filepath.Ext(normalized), ".strm") {
		return result, ErrMediaPreviewUnsupported
	}
	rootFile, err := openMediaRoot(cfg, root)
	if err != nil {
		return result, err
	}
	defer rootFile.Close()
	file, err := openBeneath(rootFile, normalized, false)
	if err != nil {
		return result, ErrMediaEntryNotFound
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return result, ErrMediaEntryNotFound
	}
	if info.Size() > maxSTRMBytes {
		return result, ErrMediaPreviewTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSTRMBytes+1))
	if err != nil {
		return result, ErrMediaEntryNotFound
	}
	if len(data) > maxSTRMBytes {
		return result, ErrMediaPreviewTooLarge
	}
	if !utf8.Valid(data) {
		return result, ErrMediaTextInvalid
	}
	result.Content = string(data)
	for _, line := range strings.Split(result.Content, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, ";") {
			continue
		}
		target, valid := validateSTRMTarget(line)
		if !valid {
			result.Warning = "第一条有效内容不是绝对 HTTP(S) 地址；未访问该地址。"
			return result, nil
		}
		result.Valid = true
		result.Target = target
		return result, nil
	}
	result.Warning = "文件中没有可用的 HTTP(S) 地址；未访问任何远端地址。"
	return result, nil
}

func ReadRemoteImagePreview(ctx context.Context, rawURL string) (MediaPreview, error) {
	data, extension, reason, err := downloadMetadataImage(ctx, rawURL, maxImageBytes, 0, nil, "preview")
	if err != nil {
		return MediaPreview{}, err
	}
	if reason != "" || len(data) == 0 {
		return MediaPreview{}, ErrRemoteImageUnavailable
	}
	format, _ := sniffImage(data)
	if format == "" || extension == "" {
		return MediaPreview{}, ErrRemoteImageUnavailable
	}
	return MediaPreview{Data: data, ContentType: "image/" + format}, nil
}

func isImageExtension(extension string) bool {
	switch strings.ToLower(extension) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	default:
		return false
	}
}

// NFOPreview returns exactly the XML serialization used by archive commit without
// creating or modifying a file.
func NFOPreview(md metadata.Metadata) ([]byte, error) {
	if strings.TrimSpace(md.Number) == "" || strings.TrimSpace(md.Title) == "" {
		return nil, errors.New("NFO 预览需要作品编号和标题")
	}
	return makeNFO(md)
}
