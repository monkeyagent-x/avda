package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"avda/internal/files"
)

const (
	localSearchEntryLimit = 50000
	localIndexTTL         = 5 * time.Second
)

var localVideoExtensions = map[string]struct{}{
	".avi": {}, ".flv": {}, ".iso": {}, ".m2ts": {}, ".m4v": {},
	".mkv": {}, ".mov": {}, ".mp4": {}, ".mpeg": {}, ".mpg": {},
	".ogv": {}, ".strm": {}, ".ts": {}, ".vob": {}, ".webm": {}, ".wmv": {},
}

type localSearchRoot struct {
	label string
	path  string
	key   string
}

type indexedLocalEntry struct {
	item        Item
	searchText  string
	lowerTitle  string
	lowerRel    string
	nfoRoot     string
	nfoRelative string
}

type localIndexSnapshot struct {
	entries       []indexedLocalEntry
	walkableRoots int
	rootMtimes    []int64
	builtAt       time.Time
}

type localAdapter struct {
	roots []localSearchRoot
	mu    sync.RWMutex
	cache *localIndexSnapshot
}

// NewLocalAdapter searches only administrator-configured roots. Returned
// summaries are relative paths so the API never exposes the host's root path.
func NewLocalAdapter(configuredRoots []string) Adapter {
	return NewLocalAdapterWithLabels(configuredRoots)
}

// NewLocalAdapterWithLabels keeps each configured root's purpose visible in
// search results. SourcePath stays relative to that root so callers can pass
// import-root results to the read-only file preview without guessing which
// local root produced a match.
func NewLocalAdapterWithLabels(configuredRoots []string, labels ...string) Adapter {
	return NewLocalAdapterWithRootKeys(configuredRoots, labels, nil)
}

func NewLocalAdapterWithRootKeys(configuredRoots, labels, rootKeys []string) Adapter {
	adapter := &localAdapter{roots: make([]localSearchRoot, 0, len(configuredRoots))}
	for index, configured := range configuredRoots {
		configured = strings.TrimSpace(configured)
		if configured == "" {
			continue
		}
		absolute, err := filepath.Abs(configured)
		if err != nil {
			absolute = filepath.Clean(configured)
		}
		label := ""
		if index < len(labels) {
			label = strings.TrimSpace(labels[index])
		}
		if label == "" {
			label = filepath.Base(filepath.Clean(absolute))
		}
		if label == "." || label == string(filepath.Separator) || label == "" {
			label = "local"
		}
		key := ""
		if index < len(rootKeys) {
			key = strings.TrimSpace(rootKeys[index])
		}
		adapter.roots = append(adapter.roots, localSearchRoot{label: label, path: filepath.Clean(absolute), key: key})
	}
	return adapter
}

func (a *localAdapter) rootMtimes() []int64 {
	mtimes := make([]int64, len(a.roots))
	for i, root := range a.roots {
		if info, err := os.Stat(root.path); err == nil {
			mtimes[i] = info.ModTime().UnixNano()
		}
	}
	return mtimes
}

func sameInt64Slice(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *localAdapter) snapshot(ctx context.Context) (*localIndexSnapshot, error) {
	now := time.Now()
	a.mu.RLock()
	cached := a.cache
	a.mu.RUnlock()
	if cached != nil && now.Sub(cached.builtAt) < localIndexTTL {
		if sameInt64Slice(cached.rootMtimes, a.rootMtimes()) {
			return cached, nil
		}
	}

	entries := make([]indexedLocalEntry, 0, 256)
	seen := make(map[string]struct{})
	visited := 0
	walkableRoots := 0
	mtimes := make([]int64, len(a.roots))
	for idx, root := range a.roots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resolved, err := filepath.EvalSymlinks(root.path)
		if err != nil {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			continue
		}
		mtimes[idx] = info.ModTime().UnixNano()
		resolved = filepath.Clean(resolved)
		cleanRootLabel := cleanDisplayText(root.label)
		walkErr := filepath.WalkDir(resolved, func(current string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if current == resolved {
					return walkErr
				}
				if entry != nil && entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			visited++
			if visited > localSearchEntryLimit {
				return errLocalSearchLimit
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			ext := filepath.Ext(entry.Name())
			if _, supported := localVideoExtensions[strings.ToLower(ext)]; !supported {
				return nil
			}
			relative, err := filepath.Rel(resolved, current)
			if err != nil || len(relative) > 2048 {
				return nil
			}
			canonical := filepath.Clean(current)
			if _, duplicate := seen[canonical]; duplicate {
				return nil
			}
			seen[canonical] = struct{}{}
			base := filepath.Base(current)
			title := cleanDisplayText(strings.TrimSuffix(base, ext))
			digest := sha256.Sum256([]byte(canonical))
			relativePath := filepath.ToSlash(relative)
			cleanRel := cleanDisplayText(relativePath)
			indexed := indexedLocalEntry{
				item: Item{
					ID:         "local-" + hex.EncodeToString(digest[:12]),
					Title:      title,
					Kind:       "本地视频",
					Summary:    cleanRel,
					RootLabel:  cleanRootLabel,
					RootKey:    root.key,
					SourcePath: cleanRel,
				},
				searchText: strings.ToLower(relativePath),
				lowerTitle: strings.ToLower(title),
				lowerRel:   strings.ToLower(relative),
			}
			if strings.EqualFold(ext, ".strm") {
				indexed.nfoRoot, indexed.nfoRelative = resolved, relative
			}
			entries = append(entries, indexed)
			return nil
		})
		if walkErr == nil || errors.Is(walkErr, errLocalSearchLimit) {
			walkableRoots++
		}
		if walkErr != nil && !errors.Is(walkErr, errLocalSearchLimit) && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(walkErr, errLocalSearchLimit) {
			break
		}
	}
	snap := &localIndexSnapshot{
		entries:       entries,
		walkableRoots: walkableRoots,
		rootMtimes:    mtimes,
		builtAt:       time.Now(),
	}
	a.mu.Lock()
	a.cache = snap
	a.mu.Unlock()
	return snap, nil
}

func (a *localAdapter) Search(ctx context.Context, query string, limit int) ([]Item, error) {
	if a == nil || len(a.roots) == 0 {
		return nil, ErrNotConfigured
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return []Item{}, nil
	}
	if limit < 1 || limit > ResultLimit {
		limit = ResultLimit
	}
	if ctx == nil {
		ctx = context.Background()
	}
	snap, err := a.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if snap.walkableRoots == 0 {
		return nil, &AdapterError{Status: "unavailable", Message: "本地搜索根目录不可用，请检查服务器配置和权限"}
	}
	needle := strings.ToLower(query)
	candidates := make([]localCandidate, 0, min(limit*2, len(snap.entries)))
	for i := range snap.entries {
		entry := &snap.entries[i]
		if !strings.Contains(entry.searchText, needle) {
			continue
		}
		score := 2
		if entry.lowerTitle == needle {
			score = 0
		} else if strings.Contains(entry.lowerTitle, needle) {
			score = 1
		}
		candidates = append(candidates, localCandidate{
			item:        entry.item,
			score:       score,
			path:        entry.lowerRel,
			nfoRoot:     entry.nfoRoot,
			nfoRelative: entry.nfoRelative,
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score < candidates[j].score
		}
		if len(candidates[i].path) != len(candidates[j].path) {
			return len(candidates[i].path) < len(candidates[j].path)
		}
		return candidates[i].path < candidates[j].path
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	items := make([]Item, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.nfoRoot != "" {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			nfo := files.ReadAdjacentNFO(candidate.nfoRoot, candidate.nfoRelative)
			if nfo.Valid {
				if nfo.Title != "" {
					candidate.item.Title = cleanDisplayText(nfo.Title)
				}
				candidate.item.Number = cleanDisplayText(nfo.Number)
				candidate.item.Date = cleanDisplayText(nfo.ReleaseDate)
				candidate.item.Studio = cleanDisplayText(nfo.Maker)
				for _, actor := range nfo.Actors {
					candidate.item.Actors = append(candidate.item.Actors, cleanDisplayText(actor))
				}
			}
		}
		items = append(items, candidate.item)
	}
	return items, nil
}

type localCandidate struct {
	item                 Item
	score                int
	path                 string
	nfoRoot, nfoRelative string
}

var errLocalSearchLimit = errors.New("local search entry limit reached")

func cleanDisplayText(value string) string {
	return strings.Map(func(character rune) rune {
		if character < 0x20 || character == 0x7f {
			return ' '
		}
		return character
	}, value)
}
