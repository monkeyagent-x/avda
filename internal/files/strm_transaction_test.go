package files

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"avda/internal/metadata"
)

func TestSTRMArchiveTransactionModes(t *testing.T) {
	const stream = " \r\nhttps://example.invalid/redirect?id=0123456789abcdefg\r\n"
	for _, mode := range []string{"move", "direct_move", "copy"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			cfg, req := fixture(t)
			uid, gid := os.Geteuid(), os.Getegid()
			cfg.FileMode, cfg.DirMode, cfg.UID, cfg.GID = 0600, 0700, &uid, &gid
			req.TransferMode = mode
			req.SourcePath = "work/IPX-535-LTX.STRM"
			md := metadata.Metadata{Number: "IPX-535", Title: "Example"}
			req.MetadataDigest = MetadataDigest(md)
			put(t, cfg.ImportRoot, req.SourcePath)
			source := filepath.Join(cfg.ImportRoot, req.SourcePath)
			if err := os.WriteFile(source, []byte(stream), 0644); err != nil {
				t.Fatal(err)
			}
			originalInfo, err := os.Stat(source)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := BuildWithMetadata(ctx, cfg, req, md)
			if err != nil || len(plan.Blockers) != 0 {
				t.Fatalf("plan = %+v, %v", plan, err)
			}
			const task = "strm-transaction"
			receipt, err := CommitWithProgress(ctx, cfg, req, plan, task, md, nil)
			if err != nil || receipt.TransferMode != mode || len(receipt.Files) != 2 {
				t.Fatalf("receipt = %+v, %v", receipt, err)
			}
			const name = "IPX-535-LTX.strm"
			outDir := filepath.Join(cfg.LibraryRoot, receipt.TargetDirectory)
			out := filepath.Join(outDir, name)
			body, err := os.ReadFile(out)
			if err != nil || string(body) != stream {
				t.Fatalf("published STRM = %q, %v", body, err)
			}
			archive := ArchivedFile{}
			for _, file := range receipt.Files {
				if file.Path == name {
					archive = file
				}
			}
			if archive.Kind != "video" || archive.Size != int64(len(stream)) || ((archive.Fingerprint != "") != (mode == "direct_move")) || ((archive.SHA256 != "") != (mode != "direct_move")) {
				t.Fatalf("STRM receipt entry = %+v", archive)
			}
			manifest := filepath.Join(outDir, receiptName(task))
			for _, path := range []string{out, filepath.Join(outDir, "IPX-535.nfo"), manifest} {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				stat := info.Sys().(*syscall.Stat_t)
				if info.Mode().Perm() != cfg.FileMode || int(stat.Uid) != uid || int(stat.Gid) != gid {
					t.Errorf("permissions for %s = %o, uid %d, gid %d", path, info.Mode().Perm(), stat.Uid, stat.Gid)
				}
				if path == out && os.SameFile(originalInfo, info) != (mode == "direct_move") {
					t.Errorf("published STRM and source had the same inode: %t", os.SameFile(originalInfo, info))
				}
			}
			blob, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var persisted Receipt
			if err := json.Unmarshal(blob, &persisted); err != nil || persisted.TransferMode != mode || persisted.TaskID != task || !persisted.CompletedAt.Equal(receipt.CompletedAt) {
				t.Fatalf("persisted receipt = %+v, %v", persisted, err)
			}
			again, err := CommitWithProgress(ctx, cfg, req, plan, task, md, nil)
			if err != nil || !again.CompletedAt.Equal(receipt.CompletedAt) {
				t.Fatalf("receipt reentry = %+v, %v", again, err)
			}
			if mode == "copy" {
				body, err := os.ReadFile(source)
				if err != nil || string(body) != stream {
					t.Fatalf("copy source = %q, %v", body, err)
				}
			} else if _, err := os.Stat(source); !os.IsNotExist(err) {
				t.Fatalf("source still exists or cannot be checked: %v", err)
			}
		})
	}
}

func TestSTRMPhysicalVideoNameClash(t *testing.T) {
	for _, tc := range []struct {
		name, source, physical string
		includeSidecars        bool
	}{
		{name: "directory", source: "work", physical: "work/ipx-535-ltx.mp4"},
		{name: "selected STRM with sidecars", source: "work/IPX-535-LTX.STRM", physical: "work/ipx-535-ltx.mp4", includeSidecars: true},
		{name: "selected STRM without sidecars", source: "work/IPX-535-LTX.STRM", physical: "work/IPX-535-LTX.webm"},
		{name: "selected physical video", source: "work/ipx-535-ltx.mp4", physical: "work/ipx-535-ltx.mp4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			cfg, req := fixture(t)
			const stream = "work/IPX-535-LTX.STRM"
			put(t, cfg.ImportRoot, stream)
			put(t, cfg.ImportRoot, tc.physical)
			req.SourcePath, req.IncludeSidecars = tc.source, tc.includeSidecars
			md := metadata.Metadata{Number: "IPX-535", Title: "Example"}
			req.MetadataDigest = MetadataDigest(md)
			plan, err := BuildWithMetadata(ctx, cfg, req, md)
			if err != nil {
				t.Fatal(err)
			}
			foundClash := false
			for _, blocker := range plan.Blockers {
				if strings.Contains(blocker, "STRM") && strings.Contains(blocker, stream) && strings.Contains(blocker, tc.physical) {
					foundClash = true
				}
			}
			if !foundClash {
				t.Fatalf("missing explicit clash blocker: %v", plan.Blockers)
			}
			if _, err := CommitWithProgress(ctx, cfg, req, plan, "strm-clash", md, nil); err == nil {
				t.Fatal("commit accepted a blocked plan")
			}
			if _, err := os.Stat(filepath.Join(cfg.LibraryRoot, plan.TargetDirectory)); !os.IsNotExist(err) {
				t.Fatalf("blocked plan published its target: %v", err)
			}
		})
	}
}

func TestSTRMMultipartNamesAndSidecars(t *testing.T) {
	cfg, req := fixture(t)
	req.IncludeSidecars = true
	want := map[string]string{
		"IPX-535-CD1.STRM":          "IPX-535-CD1.strm",
		"IPX-535-CD1.zh.ass":        "IPX-535-CD1.zh.ass",
		"IPX-535-CD1.nfo":           "IPX-535-CD1.nfo",
		"IPX-535-CD1-poster.jpg":    "IPX-535-CD1-poster.jpg",
		"IPX-535-CD2.strm":          "IPX-535-CD2.strm",
		"IPX-535-CD2-landscape.png": "IPX-535-CD2-landscape.png",
		"IPX-535-CD2-backdrop.jpg":  "IPX-535-CD2-backdrop.jpg",
	}
	for file := range want {
		put(t, cfg.ImportRoot, filepath.Join(req.SourcePath, file))
	}
	plan, err := Build(context.Background(), cfg, req)
	if err != nil || len(plan.Blockers) != 0 {
		t.Fatalf("multipart plan = %+v, %v", plan, err)
	}
	for _, entry := range plan.Entries {
		if entry.Source == "" {
			continue
		}
		source := filepath.Base(entry.Source)
		expected, exists := want[source]
		if !exists || filepath.Base(entry.Target) != expected {
			t.Errorf("unexpected target for %s: %s", source, entry.Target)
		}
		if entry.Kind != "video" && entry.AssociatedVideo == "" {
			t.Errorf("missing STRM association for %s", source)
		}
		delete(want, source)
	}
	if len(want) > 0 {
		t.Fatalf("missing source entries: %v", want)
	}
}

func TestSTRMPhysicalVideoSameStemInSeparateDirectories(t *testing.T) {
	cfg, req := fixture(t)
	put(t, cfg.ImportRoot, "work/streams/IPX-535.strm")
	put(t, cfg.ImportRoot, "work/videos/IPX-535.mp4")
	plan, err := Build(context.Background(), cfg, req)
	if err != nil || len(plan.Blockers) != 0 {
		t.Fatalf("files in separate directories blocked the plan: %+v, %v", plan, err)
	}
}
