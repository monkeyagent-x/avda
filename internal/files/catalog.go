package files

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	mediaCatalogEntryLimit = 50000
	mediaCatalogItemLimit  = 20000
)

// MediaCatalogItem is a read-only view of one local video and adjacent NFO.
// Paths are relative to a configured root so they can be passed to media APIs.
type MediaCatalogItem struct {
	ID         string   `json:"id"`
	Root       string   `json:"root"`
	RootLabel  string   `json:"root_label"`
	Path       string   `json:"path"`
	CoverPath  string   `json:"cover_path,omitempty"`
	CoverURL   string   `json:"cover_url,omitempty"`
	Source     string   `json:"source"`
	SourceID   string   `json:"source_id,omitempty"`
	SourceURL  string   `json:"source_url,omitempty"`
	Sources    []string `json:"sources"`
	IsLocal    bool     `json:"is_local"`
	LocalKnown bool     `json:"local_known"`
	Number     string   `json:"number,omitempty"`
	Title      string   `json:"title"`
	Maker      string   `json:"maker,omitempty"`
	Actors     []string `json:"actors"`
	Date       string   `json:"date,omitempty"`
}

type MediaCatalog struct {
	Items     []MediaCatalogItem `json:"items"`
	Truncated bool               `json:"truncated"`
}

type catalogRoot struct{ key, label, path string }

// BuildMediaCatalog indexes only configured roots. WalkDir does not follow
// symlinks; the explicit entry cap keeps an accidental root choice bounded.
func BuildMediaCatalog(ctx context.Context, cfg Config) (MediaCatalog, error) {
	roots := make([]catalogRoot, 0, len(cfg.ImportRoots)+2)
	imports := cfg.ImportRoots
	if len(imports) == 0 && strings.TrimSpace(cfg.ImportRoot) != "" {
		imports = []string{cfg.ImportRoot}
	}
	keys := ConfiguredImportRootKeys(Config{ImportRoots: imports})
	for i, root := range imports {
		if strings.TrimSpace(root) == "" {
			continue
		}
		key := "import"
		if i < len(keys) {
			key = keys[i]
		}
		roots = append(roots, catalogRoot{key: key, label: "导入目录", path: root})
	}
	if strings.TrimSpace(cfg.LibraryRoot) != "" {
		roots = append(roots, catalogRoot{key: "library", label: "媒体库", path: cfg.LibraryRoot})
	}
	catalog := MediaCatalog{Items: []MediaCatalogItem{}}
	visited := 0
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return catalog, err
		}
		resolved, err := filepath.EvalSymlinks(root.path)
		if err != nil {
			continue
		}
		resolved, err = filepath.Abs(resolved)
		if err != nil {
			continue
		}
		rootInfo, err := os.Stat(resolved)
		if err != nil || !rootInfo.IsDir() {
			continue
		}
		rootFile, err := openRoot(resolved)
		if err != nil {
			continue
		}
		walkErr := filepath.WalkDir(resolved, func(current string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				return nil
			}
			visited++
			if visited > mediaCatalogEntryLimit {
				catalog.Truncated = true
				return fs.SkipAll
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			if !isCatalogVideo(entry.Name()) {
				return nil
			}
			relative, err := filepath.Rel(resolved, current)
			if err != nil {
				return nil
			}
			relative = filepath.ToSlash(relative)
			catalog.Items = append(catalog.Items, catalogItem(root, rootFile, relative, current, entry.Name()))
			if len(catalog.Items) >= mediaCatalogItemLimit {
				catalog.Truncated = true
				return fs.SkipAll
			}
			return nil
		})
		rootFile.Close()
		if walkErr != nil && walkErr != fs.SkipAll && ctx.Err() != nil {
			return catalog, ctx.Err()
		}
		if catalog.Truncated {
			break
		}
	}
	sort.Slice(catalog.Items, func(i, j int) bool {
		if catalog.Items[i].Number != catalog.Items[j].Number {
			return strings.ToLower(catalog.Items[i].Number) < strings.ToLower(catalog.Items[j].Number)
		}
		return strings.ToLower(catalog.Items[i].Path) < strings.ToLower(catalog.Items[j].Path)
	})
	return catalog, nil
}

func isCatalogVideo(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".avi", ".flv", ".iso", ".m2ts", ".m4v", ".mkv", ".mov", ".mp4", ".mpeg", ".mpg", ".ogv", ".strm", ".ts", ".vob", ".webm", ".wmv":
		return true
	default:
		return false
	}
}

// ReadAdjacentNFO loads metadata for a root-relative media path without opening
// the media file. It uses the same sidecar lookup as the media catalog.
func ReadAdjacentNFO(root, relative string) NFOEvidence {
	if !safeRelative(relative) {
		return NFOEvidence{}
	}
	rootFile, err := openRoot(root)
	if err != nil {
		return NFOEvidence{}
	}
	defer rootFile.Close()
	return adjacentNFO(rootFile, relative, ParseMediaIdentity(relative).Number)
}

func adjacentNFO(rootFile *os.File, relative, number string) NFOEvidence {
	base := filepath.Base(relative)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	names := []string{stem + ".nfo", stem + ".NFO"}
	if strings.EqualFold(filepath.Ext(base), ".strm") && number != "" && !strings.EqualFold(number, stem) {
		// The default organizer names generated NFOs after the work number.
		names = append(names, number+".nfo", number+".NFO")
	}
	names = append(names, "movie.nfo", "movie.NFO")
	for _, name := range names {
		if raw, err := readMediaNFO(rootFile, filepath.Join(filepath.Dir(relative), name)); err == nil {
			return ParseNFOEvidence(raw)
		}
	}
	return NFOEvidence{}
}

func catalogItem(root catalogRoot, rootFile *os.File, relative, videoPath, filename string) MediaCatalogItem {
	identity := ParseMediaIdentity(filename)
	stem := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	isSTRM := strings.EqualFold(filepath.Ext(filename), ".strm")
	item := MediaCatalogItem{ID: root.key + ":" + relative, Root: root.key, RootLabel: root.label, Path: relative, Source: "local", Sources: []string{"local"}, IsLocal: true, LocalKnown: true, Number: identity.Number, Title: stem, Actors: []string{}}
	dir := filepath.Dir(videoPath)
	evidence := adjacentNFO(rootFile, filepath.FromSlash(relative), identity.Number)
	if evidence.Valid {
		if evidence.Number != "" {
			item.Number = evidence.Number
		}
		if evidence.Title != "" {
			item.Title = evidence.Title
		}
		item.Maker, item.Actors, item.Date = evidence.Maker, evidence.Actors, evidence.ReleaseDate
		for _, image := range evidence.Images {
			if image.Role == "poster" || (isSTRM && item.CoverPath == "" && image.Role == "backdrop") {
				item.CoverPath = filepath.ToSlash(filepath.Join(filepath.Dir(relative), image.Path))
				if image.Role == "poster" {
					break
				}
			}
		}
	}
	if item.CoverPath == "" && isSTRM {
		for _, role := range []string{"poster", "cover", "landscape", "backdrop"} {
			for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp", ".gif"} {
				name := stem + "-" + role + ext
				if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
					item.CoverPath = filepath.ToSlash(filepath.Join(filepath.Dir(relative), name))
					break
				}
			}
			if item.CoverPath != "" {
				break
			}
		}
	}
	if item.CoverPath == "" {
		for _, name := range []string{"poster.jpg", "folder.jpg"} {
			candidate := filepath.Join(dir, name)
			if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() {
				item.CoverPath = filepath.ToSlash(filepath.Join(filepath.Dir(relative), name))
				break
			}
		}
	}
	// The default library layout places each work under an actor directory.
	// Use that directory name as a fallback only when it is not itself a
	// recognizable work number or a reserved grouping folder.
	if len(item.Actors) == 0 && root.key == "library" {
		parts := strings.Split(relative, "/")
		if len(parts) >= 3 && !strings.HasPrefix(parts[0], "_") && ParseMediaIdentity(parts[0]).Number == "" && validActorFolderName(parts[0]) {
			item.Actors = []string{parts[0]}
		}
	}
	return item
}
