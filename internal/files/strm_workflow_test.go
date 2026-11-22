package files_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/search"
	"avda/internal/workflowscan"
)

func TestSTRMScanArchiveSearchAndCatalog(t *testing.T) {
	ctx := context.Background()
	cfg := files.Config{ImportRoot: t.TempDir(), LibraryRoot: t.TempDir()}
	const (
		number   = "SSIS-953"
		video    = "SSIS-953-LTX.strm"
		subtitle = "SSIS-953-LTX.srt"
		artwork  = "SSIS-953-LTX-poster.jpg"
		stream   = "# generated reference\r\nhttps://example.invalid/redirect?pickcode=0123456789abcdefg\r\n"
		srt      = "1\n00:00:00,000 --> 00:00:01,000\nExample\n"
	)
	work := filepath.Join(cfg.ImportRoot, "incoming")
	if err := os.Mkdir(work, 0755); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{video: stream, subtitle: srt, artwork: "poster", video + ".part": ""} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}

	scanConfig := workflowscan.Config{Root: cfg.ImportRoot, Recursive: true, ExtractJAVNumber: true}
	now := time.Now()
	const window = time.Minute
	incomplete := workflowscan.Scan(ctx, scanConfig, nil, now, window)
	if !incomplete.Complete || incomplete.SkippedIncomplete != 1 || len(incomplete.Observations) != 0 || len(incomplete.Candidates) != 0 {
		t.Fatalf("scan with incomplete marker = %+v", incomplete)
	}
	if err := os.Remove(filepath.Join(work, video+".part")); err != nil {
		t.Fatal(err)
	}
	first := workflowscan.Scan(ctx, scanConfig, nil, now, window)
	if !first.Complete || len(first.Observations) != 1 || first.WaitingForStability != 1 || len(first.Candidates) != 0 {
		t.Fatalf("first scan = %+v", first)
	}
	observation := first.Observations[0]
	stable := workflowscan.Scan(ctx, scanConfig, map[string]workflowscan.Observation{observation.Path: observation}, now.Add(window), window)
	if !stable.Complete || len(stable.Candidates) != 1 || stable.Candidates[0].JAVNumber != number || stable.Candidates[0].Path != "incoming/"+video {
		t.Fatalf("stable scan = %+v", stable)
	}
	candidate := stable.Candidates[0]

	adapter := search.NewLocalAdapter([]string{cfg.ImportRoot, cfg.LibraryRoot})
	matches, err := adapter.Search(ctx, number, 10)
	if err != nil || len(matches) != 1 || matches[0].SourcePath != candidate.Path {
		t.Fatalf("import search = %+v, %v", matches, err)
	}

	md := metadata.Metadata{Number: number, Title: "Stream archive title", Actors: []string{"Example Actor"}}
	wantTitle := number + " " + md.Title
	req := files.Request{SourcePath: candidate.Path, Identity: candidate.JAVNumber, IncludeSidecars: true, MetadataDigest: files.MetadataDigest(md)}
	plan, err := files.BuildWithMetadata(ctx, cfg, req, md)
	if err != nil || len(plan.Blockers) != 0 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	const task = "strm-workflow"
	receipt, err := files.CommitWithProgress(ctx, cfg, req, plan, task, md, nil)
	if err != nil || receipt.TargetDirectory != number || len(receipt.Files) != 4 {
		t.Fatalf("receipt = %+v, %v", receipt, err)
	}
	for name, expected := range map[string]string{video: stream, subtitle: srt, artwork: "poster"} {
		body, err := os.ReadFile(filepath.Join(cfg.LibraryRoot, receipt.TargetDirectory, name))
		if err != nil || string(body) != expected {
			t.Errorf("published %s = %q, %v", name, body, err)
		}
		if _, err := os.Stat(filepath.Join(work, name)); !os.IsNotExist(err) {
			t.Errorf("moved source %s still exists or cannot be checked: %v", name, err)
		}
	}
	nfo, err := files.ReadMediaNFO(cfg, "library", number+"/"+number+".nfo")
	if got := files.ParseNFOEvidence(nfo); err != nil || !got.Valid || got.Number != number || got.Title != wantTitle {
		t.Fatalf("generated NFO = %+v, %v", got, err)
	}
	again, err := files.CommitWithProgress(ctx, cfg, req, plan, task, md, nil)
	if err != nil || !again.CompletedAt.Equal(receipt.CompletedAt) {
		t.Fatalf("receipt verification on reentry = %+v, %v", again, err)
	}

	matches, err = adapter.Search(ctx, number, 10)
	if err != nil || len(matches) != 1 || matches[0].SourcePath != number+"/"+video || matches[0].Number != number || matches[0].Title != wantTitle {
		t.Fatalf("library search = %+v, %v", matches, err)
	}
	catalog, err := files.BuildMediaCatalog(ctx, cfg)
	if err != nil || len(catalog.Items) != 1 {
		t.Fatalf("catalog = %+v, %v", catalog, err)
	}
	item := catalog.Items[0]
	if item.Root != "library" || item.Path != number+"/"+video || item.CoverPath != number+"/"+artwork || item.Number != number || item.Title != wantTitle || len(item.Actors) != 1 || item.Actors[0] != md.Actors[0] {
		t.Fatalf("catalog item = %+v", item)
	}
	if err := files.ValidateVideoPath(cfg, item.Root, item.Path); err != nil {
		t.Fatalf("catalog STRM cannot serve as a video asset: %v", err)
	}
}
