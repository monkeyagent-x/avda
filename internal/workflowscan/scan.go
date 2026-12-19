// Package workflowscan provides a read-only scanner for configured media roots.
// The root must come from trusted application configuration, never from a
// browser request or other user-controlled path.
package workflowscan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	defaultMaxEntries    = 50_000
	defaultMaxCandidates = 10_000
)

// Config controls one scan. Root is a local directory from trusted
// configuration. Zero limits use safe defaults.
type Config struct {
	Root             string
	Recursive        bool
	ExtractJAVNumber bool
	MaxEntries       int
	MaxCandidates    int
}

// Observation is the data callers should persist between scans. FirstSeenAt
// starts over when size or modification time changes; LastSeenAt records the
// current scan time. Path is always relative to the configured root and uses
// slash separators.
type Observation struct {
	Path        string    `json:"path"`
	Size        int64     `json:"size"`
	ModTime     time.Time `json:"mtime"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

// Candidate is a regular video file whose size and modification time have
// matched a prior observation for the entire requested stability window.
// JAVNumber is empty unless optional conservative extraction finds exactly one
// distinct recognizable code in the filename.
type Candidate struct {
	Observation
	RootID        string `json:"root_id,omitempty"`
	JAVNumber     string `json:"jav_number,omitempty"`
	ReleaseItemID string `json:"release_item_id,omitempty"`
	ReleaseTitle  string `json:"release_item_title,omitempty"`
}

// Issue describes an entry that prevented the scan from being complete.
// Expected skips such as symlinks and non-video files do not produce issues.
type Issue struct {
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

func (i Issue) Error() string {
	if i.Path == "" {
		return i.Message
	}
	return fmt.Sprintf("%s: %s", i.Path, i.Message)
}

// Result contains observations found during the scan, stable candidates,
// visited-entry count, and any issues. Candidates are withheld if any issue
// makes the scan incomplete. Callers should only replace their persisted
// observation map when Complete is true; otherwise unreadable paths could be
// mistaken for files that disappeared.
type Result struct {
	Observations        []Observation `json:"observations"`
	Candidates          []Candidate   `json:"candidates"`
	Issues              []Issue       `json:"issues,omitempty"`
	VisitedEntries      int           `json:"visited_entries"`
	WaitingForStability int           `json:"waiting_for_stability"`
	SkippedIncomplete   int           `json:"skipped_incomplete"`
	Complete            bool          `json:"complete"`
}

var videoExtensions = map[string]struct{}{
	".3gp": {}, ".asf": {}, ".avi": {}, ".divx": {}, ".flv": {},
	".m2ts": {}, ".m4v": {}, ".mkv": {}, ".mov": {}, ".mp4": {},
	".mpeg": {}, ".mpg": {}, ".mts": {}, ".ogv": {}, ".rm": {},
	".rmvb": {}, ".strm": {}, ".ts": {}, ".vob": {}, ".webm": {}, ".wmv": {},
}

// IsVideoPath reports whether a path has a supported video extension.
func IsVideoPath(value string) bool {
	_, ok := videoExtensions[strings.ToLower(filepath.Ext(value))]
	return ok
}

var javNumberPattern = regexp.MustCompile(`(?i)[A-Z0-9]{2,10}-[0-9]{2,6}`)

// ExtractJAVNumberFromPath returns a catalog number only when the basename
// (or, if the basename has none, its direct parent directory) contains exactly
// one distinct recognizable code with a letter-bearing prefix.
func ExtractJAVNumberFromPath(relativePath string) string {
	clean := filepath.FromSlash(relativePath)
	base := filepath.Base(clean)
	if code := extractJAVNumber(base); code != "" {
		return code
	}
	parent := filepath.Base(filepath.Dir(clean))
	if parent == "" || parent == "." || parent == string(filepath.Separator) {
		return ""
	}
	return extractJAVNumber(parent)
}

// Scan walks the configured root without changing files. prior is keyed by
// root-relative slash paths and should contain the previous complete scan's
// observations. A file is eligible only when its current size and mtime match
// the prior observation and FirstSeenAt is at least stabilityWindow before
// now. A first observation never becomes a candidate in the same scan.
func Scan(ctx context.Context, config Config, prior map[string]Observation, now time.Time, stabilityWindow time.Duration) Result {
	result := Result{}
	if ctx == nil {
		ctx = context.Background()
	}
	if config.Root == "" {
		result.addIssue("", "configured root is empty")
		return result
	}
	if stabilityWindow <= 0 {
		result.addIssue("", "stability window must be greater than zero")
		return result
	}
	if config.MaxEntries < 0 || config.MaxCandidates < 0 {
		result.addIssue("", "entry and candidate limits cannot be negative")
		return result
	}
	if now.IsZero() {
		result.addIssue("", "scan time is zero")
		return result
	}

	rootPath, err := filepath.Abs(filepath.Clean(config.Root))
	if err != nil {
		result.addIssue(config.Root, "resolve configured root: "+err.Error())
		return result
	}
	rootInfo, err := os.Lstat(rootPath)
	if err != nil {
		result.addIssue(config.Root, "inspect configured root: "+err.Error())
		return result
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		result.addIssue(config.Root, "configured root is a symlink")
		return result
	}
	if !rootInfo.IsDir() {
		result.addIssue(config.Root, "configured root is not a directory")
		return result
	}

	root, err := os.OpenRoot(rootPath)
	if err != nil {
		result.addIssue(config.Root, "open configured root: "+err.Error())
		return result
	}
	openedRootInfo, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		result.addIssue(config.Root, "inspect opened root: "+err.Error())
		return result
	}
	if !os.SameFile(rootInfo, openedRootInfo) {
		_ = root.Close()
		result.addIssue(config.Root, "configured root changed while opening it")
		return result
	}

	maxEntries := config.MaxEntries
	if maxEntries == 0 {
		maxEntries = defaultMaxEntries
	}
	maxCandidates := config.MaxCandidates
	if maxCandidates == 0 {
		maxCandidates = defaultMaxCandidates
	}
	now = now.UTC()
	result.Complete = true

	stopWalk := false
	var walkDir func(string)
	walkDir = func(relDir string) {
		if stopWalk {
			return
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			result.addIssue(displayPath(relDir), "scan cancelled: "+ctxErr.Error())
			stopWalk = true
			return
		}

		// Lstat first so directories reached through symlinks are skipped. Root
		// methods provide a second containment boundary for every filesystem call.
		dirInfo, statErr := root.Lstat(relDir)
		if statErr != nil {
			result.addIssue(displayPath(relDir), "inspect directory: "+statErr.Error())
			return
		}
		if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			return
		}

		dir, openErr := root.Open(relDir)
		if openErr != nil {
			result.addIssue(displayPath(relDir), "open directory: "+openErr.Error())
			return
		}
		openedInfo, infoErr := dir.Stat()
		if infoErr != nil {
			_ = dir.Close()
			result.addIssue(displayPath(relDir), "inspect opened directory: "+infoErr.Error())
			return
		}
		if !os.SameFile(dirInfo, openedInfo) || !openedInfo.IsDir() {
			_ = dir.Close()
			return
		}
		entries, readErr := dir.ReadDir(-1)
		closeErr := dir.Close()
		if readErr != nil {
			result.addIssue(displayPath(relDir), "read directory: "+readErr.Error())
			return
		}
		if closeErr != nil {
			result.addIssue(displayPath(relDir), "close directory: "+closeErr.Error())
			return
		}

		for _, entry := range entries {
			if stopWalk {
				return
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				result.addIssue(displayPath(relDir), "scan cancelled: "+ctxErr.Error())
				stopWalk = true
				return
			}
			if result.VisitedEntries >= maxEntries {
				result.addIssue(displayPath(relDir), fmt.Sprintf("visited-entry limit reached (%d)", maxEntries))
				stopWalk = true
				return
			}
			result.VisitedEntries++
			if strings.Contains(entry.Name(), `\`) {
				result.addIssue(displayPath(relDir), "entry name contains a non-portable path separator")
				continue
			}

			relPath := entry.Name()
			if relDir != "." {
				relPath = filepath.Join(relDir, entry.Name())
			}
			relPath = filepath.Clean(relPath)
			if !isContainedPath(rootPath, filepath.Join(rootPath, relPath)) {
				result.addIssue(displayPath(relPath), "entry resolves outside configured root")
				continue
			}

			info, entryErr := root.Lstat(relPath)
			if entryErr != nil {
				result.addIssue(displayPath(relPath), "inspect entry: "+entryErr.Error())
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if info.IsDir() {
				if config.Recursive {
					walkDir(relPath)
				}
				continue
			}
			if !info.Mode().IsRegular() || !isVideoFile(entry.Name()) {
				continue
			}
			incomplete, markerErr := hasIncompleteDownloadMarker(root, relPath)
			if markerErr != nil {
				result.addIssue(displayPath(relPath), "inspect download completion marker: "+markerErr.Error())
				continue
			}
			if incomplete {
				// Once the downloader removes its marker, the stability window starts fresh.
				result.SkippedIncomplete++
				continue
			}

			observation := observe(relPath, info, now, prior)
			result.Observations = append(result.Observations, observation)
			if observation.FirstSeenAt.IsZero() || now.Sub(observation.FirstSeenAt) < stabilityWindow {
				result.WaitingForStability++
				continue
			}
			if len(result.Candidates) >= maxCandidates {
				result.addIssue(displayPath(relPath), fmt.Sprintf("stable-candidate limit reached (%d)", maxCandidates))
				stopWalk = true
				return
			}
			candidate := Candidate{Observation: observation}
			if config.ExtractJAVNumber {
				candidate.JAVNumber = extractJAVNumber(entry.Name())
			}
			result.Candidates = append(result.Candidates, candidate)
		}
	}

	walkDir(".")
	if closeErr := root.Close(); closeErr != nil {
		result.addIssue(config.Root, "close configured root: "+closeErr.Error())
	}
	sortObservations(result.Observations)
	sortCandidates(result.Candidates)
	if !result.Complete {
		result.Candidates = nil
	}
	return result
}

func hasIncompleteDownloadMarker(root *os.Root, relativePath string) (bool, error) {
	for _, suffix := range []string{".aria2", ".part", ".!qB"} {
		_, err := root.Lstat(relativePath + suffix)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

func (r *Result) addIssue(path, message string) {
	r.Complete = false
	r.Issues = append(r.Issues, Issue{Path: path, Message: message})
}

func observe(relPath string, info os.FileInfo, now time.Time, prior map[string]Observation) Observation {
	path := filepath.ToSlash(relPath)
	current := Observation{
		Path:        path,
		Size:        info.Size(),
		ModTime:     info.ModTime().UTC(),
		FirstSeenAt: now,
		LastSeenAt:  now,
	}
	previous, ok := prior[path]
	if !ok || (previous.Path != "" && previous.Path != path) || previous.Size != current.Size || !previous.ModTime.Equal(current.ModTime) {
		return current
	}
	firstSeen := previous.FirstSeenAt
	if firstSeen.IsZero() {
		firstSeen = previous.LastSeenAt
	}
	if firstSeen.IsZero() || firstSeen.After(now) {
		firstSeen = now
	}
	current.FirstSeenAt = firstSeen.UTC()
	return current
}

func isVideoFile(name string) bool {
	_, ok := videoExtensions[strings.ToLower(filepath.Ext(name))]
	return ok
}

func isContainedPath(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil || filepath.IsAbs(rel) || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func displayPath(path string) string {
	if path == "." {
		return ""
	}
	return filepath.ToSlash(path)
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func extractJAVNumber(filename string) string {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	indices := javNumberPattern.FindAllStringIndex(base, -1)
	unique := make(map[string]struct{})
	for _, span := range indices {
		start, end := span[0], span[1]
		if start > 0 && isASCIIAlphaNum(base[start-1]) {
			continue
		}
		if end < len(base) && isASCIIAlphaNum(base[end]) {
			continue
		}
		code := strings.ToUpper(base[start:end])
		prefix := strings.SplitN(code, "-", 2)[0]
		if !strings.ContainsAny(prefix, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			continue
		}
		unique[code] = struct{}{}
		if len(unique) > 1 {
			return ""
		}
	}
	for code := range unique {
		return code
	}
	return ""
}

func sortObservations(observations []Observation) {
	sort.Slice(observations, func(i, j int) bool { return observations[i].Path < observations[j].Path })
}

func sortCandidates(candidates []Candidate) {
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Path < candidates[j].Path })
}
