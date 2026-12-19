package workflowscan

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScanRequiresStableMatchingObservation(t *testing.T) {
	root := t.TempDir()
	mediaPath := filepath.Join(root, "ABP-123.mkv")
	if err := os.WriteFile(mediaPath, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}

	window := time.Hour
	firstTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	config := Config{Root: root, ExtractJAVNumber: true}

	first := Scan(context.Background(), config, nil, firstTime, window)
	if !first.Complete || len(first.Observations) != 1 || len(first.Candidates) != 0 {
		t.Fatalf("first scan = %+v, want one observation and no candidate", first)
	}
	prior := observationsByPath(first.Observations)

	tooSoon := Scan(context.Background(), config, prior, firstTime.Add(window-time.Second), window)
	if !tooSoon.Complete || len(tooSoon.Candidates) != 0 {
		t.Fatalf("scan before stability window = %+v, want no candidate", tooSoon)
	}

	stableAt := firstTime.Add(window + time.Second)
	stable := Scan(context.Background(), config, observationsByPath(tooSoon.Observations), stableAt, window)
	if !stable.Complete || len(stable.Candidates) != 1 {
		t.Fatalf("stable scan = %+v, want one candidate", stable)
	}
	if stable.Candidates[0].JAVNumber != "ABP-123" {
		t.Fatalf("candidate JAV number = %q, want ABP-123", stable.Candidates[0].JAVNumber)
	}

	if err := os.WriteFile(mediaPath, []byte("changed and larger"), 0o600); err != nil {
		t.Fatal(err)
	}
	changedAt := stableAt.Add(time.Second)
	changed := Scan(context.Background(), config, observationsByPath(stable.Observations), changedAt, window)
	if !changed.Complete || len(changed.Candidates) != 0 {
		t.Fatalf("changed scan = %+v, want observation reset and no candidate", changed)
	}
	if got := changed.Observations[0].FirstSeenAt; !got.Equal(changedAt) {
		t.Fatalf("changed file first-seen time = %s, want %s", got, changedAt)
	}

	stableAgainAt := changedAt.Add(window + time.Second)
	stableAgain := Scan(context.Background(), config, observationsByPath(changed.Observations), stableAgainAt, window)
	if !stableAgain.Complete || len(stableAgain.Candidates) != 1 {
		t.Fatalf("stable scan after change = %+v, want one candidate", stableAgain)
	}
}

func TestScanIgnoresIncompleteDownloadMarkersUntilTheyDisappear(t *testing.T) {
	for _, suffix := range []string{".aria2", ".part", ".!qB"} {
		t.Run(suffix, func(t *testing.T) {
			root := t.TempDir()
			mediaPath := filepath.Join(root, "HD122DS@ABP-312-C.mp4")
			if err := os.WriteFile(mediaPath, []byte("partial"), 0o600); err != nil {
				t.Fatal(err)
			}
			markerPath := mediaPath + suffix
			if err := os.WriteFile(markerPath, []byte("downloading"), 0o600); err != nil {
				t.Fatal(err)
			}

			firstTime := time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC)
			window := time.Minute
			config := Config{Root: root, ExtractJAVNumber: true}
			whileMarked := Scan(context.Background(), config, nil, firstTime, window)
			if !whileMarked.Complete || len(whileMarked.Observations) != 0 || len(whileMarked.Candidates) != 0 {
				t.Fatalf("marked partial download was observed: %+v", whileMarked)
			}

			if err := os.Remove(markerPath); err != nil {
				t.Fatal(err)
			}
			firstCompleteObservation := Scan(context.Background(), config, nil, firstTime.Add(time.Second), window)
			if !firstCompleteObservation.Complete || len(firstCompleteObservation.Observations) != 1 || len(firstCompleteObservation.Candidates) != 0 {
				t.Fatalf("newly unmarked file should start its stability window: %+v", firstCompleteObservation)
			}
			stable := Scan(context.Background(), config, observationsByPath(firstCompleteObservation.Observations), firstTime.Add(window+2*time.Second), window)
			if !stable.Complete || len(stable.Candidates) != 1 || stable.Candidates[0].JAVNumber != "ABP-312" {
				t.Fatalf("completed stable download was not recognized: %+v", stable)
			}
		})
	}
}

func TestScanRecursiveExtensionFilterAndSlashPaths(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"top.MKV":                 "video",
		"nested/episode.MP4":      "video",
		"nested/readme.txt":       "text",
		"nested/disk-image.iso":   "not a supported video extension",
		"nested/another.mkv.part": "unfinished download",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	result := Scan(context.Background(), Config{Root: root, Recursive: true}, nil, now, time.Hour)
	if !result.Complete {
		t.Fatalf("scan issues = %v", result.Issues)
	}
	if len(result.Observations) != 2 {
		t.Fatalf("observations = %+v, want two video files", result.Observations)
	}
	wantPaths := []string{"nested/episode.MP4", "top.MKV"}
	for i, want := range wantPaths {
		if result.Observations[i].Path != want {
			t.Fatalf("observation[%d].Path = %q, want %q", i, result.Observations[i].Path, want)
		}
		if strings.Contains(result.Observations[i].Path, string(filepath.Separator)) && filepath.Separator == '\\' {
			t.Fatalf("observation path is not slash-normalized: %q", result.Observations[i].Path)
		}
	}

	nonRecursive := Scan(context.Background(), Config{Root: root}, nil, now, time.Hour)
	if len(nonRecursive.Observations) != 1 || nonRecursive.Observations[0].Path != "top.MKV" {
		t.Fatalf("non-recursive observations = %+v, want only top.MKV", nonRecursive.Observations)
	}
}

func TestScanSkipsSymlinkFilesAndDirectories(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "outside.mp4")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideDir := filepath.Join(outside, "linked-dir")
	if err := os.Mkdir(outsideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "nested.mkv"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "escape.mp4")); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(root, "linked-dir")); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}

	result := Scan(context.Background(), Config{Root: root, Recursive: true}, nil, time.Now().UTC(), time.Hour)
	if !result.Complete || len(result.Observations) != 0 || len(result.Candidates) != 0 {
		t.Fatalf("symlink scan = %+v, want complete scan with symlinks skipped", result)
	}
}

func TestScanReportsCapsAndCancellation(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"one.mp4", "two.mp4"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	entryLimited := Scan(context.Background(), Config{Root: root, MaxEntries: 1}, nil, now, time.Hour)
	if entryLimited.Complete || len(entryLimited.Issues) == 0 || !strings.Contains(entryLimited.Issues[0].Message, "visited-entry limit") {
		t.Fatalf("entry-limited scan = %+v, want an explicit incomplete result", entryLimited)
	}

	prior := map[string]Observation{}
	for _, name := range []string{"one.mp4", "two.mp4"} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		prior[name] = Observation{
			Path:        name,
			Size:        info.Size(),
			ModTime:     info.ModTime(),
			FirstSeenAt: now.Add(-2 * time.Hour),
			LastSeenAt:  now.Add(-time.Hour),
		}
	}
	candidateLimited := Scan(context.Background(), Config{Root: root, MaxCandidates: 1}, prior, now, time.Hour)
	if candidateLimited.Complete || len(candidateLimited.Candidates) != 0 || len(candidateLimited.Issues) == 0 || !strings.Contains(candidateLimited.Issues[0].Message, "stable-candidate limit") {
		t.Fatalf("candidate-limited scan = %+v, want explicit incomplete result and no partial candidates", candidateLimited)
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := Scan(cancelledCtx, Config{Root: root}, nil, now, time.Hour)
	if cancelled.Complete || len(cancelled.Issues) == 0 || !strings.Contains(cancelled.Issues[0].Message, "cancelled") {
		t.Fatalf("cancelled scan = %+v, want cancellation issue", cancelled)
	}
}

func TestExtractJAVNumberLeavesAmbiguousNamesEmpty(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{name: "[abc-123] Movie.mkv", want: "ABC-123"},
		{name: "STARS-435-LTX.strm", want: "STARS-435"},
		{name: "EBOD-526-LTX.STRM", want: "EBOD-526"},
		{name: "2024-01 IPX-535.mp4", want: "IPX-535"},
		{name: "ABP-123 and IPX-456.mp4", want: ""},
		{name: "123-456.mp4", want: ""},
		{name: "movie.mp4", want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.want != "" {
				if got := ExtractJAVNumberFromPath(filepath.Join("work", test.name)); got != test.want {
					t.Fatalf("ExtractJAVNumberFromPath(%q) = %q, want %q", test.name, got, test.want)
				}
			}
			if got := extractJAVNumber(test.name); got != test.want {
				t.Fatalf("extractJAVNumber(%q) = %q, want %q", test.name, got, test.want)
			}
		})
	}
	t.Run("parent_directory_fallback", func(t *testing.T) {
		if got := ExtractJAVNumberFromPath("STAR-886/01.mp4"); got != "STAR-886" {
			t.Fatalf("ExtractJAVNumberFromPath(STAR-886/01.mp4) = %q, want STAR-886", got)
		}
		if got := ExtractJAVNumberFromPath("work/movie.mp4"); got != "" {
			t.Fatalf("ExtractJAVNumberFromPath(work/movie.mp4) = %q, want empty", got)
		}
	})
}

func observationsByPath(observations []Observation) map[string]Observation {
	result := make(map[string]Observation, len(observations))
	for _, observation := range observations {
		result[observation.Path] = observation
	}
	return result
}
