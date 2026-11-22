package files

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"avda/internal/metadata"
)

func TestBrowseMediaDirectoryAndPreviewFiles(t *testing.T) {
	importRoot, libraryRoot := t.TempDir(), t.TempDir()
	cfg := Config{ImportRoot: importRoot, LibraryRoot: libraryRoot}
	if err := os.MkdirAll(filepath.Join(importRoot, "SNOS-315"), 0755); err != nil {
		t.Fatal(err)
	}
	cover := []byte{0xff, 0xd8, 0xff, 0x00, 0x01}
	if err := os.WriteFile(filepath.Join(importRoot, "SNOS-315", "cover.jpg"), cover, 0644); err != nil {
		t.Fatal(err)
	}
	nfo := "<?xml version=\"1.0\"?>\n<movie><title>作品</title></movie>"
	if err := os.WriteFile(filepath.Join(importRoot, "SNOS-315", "movie.nfo"), []byte(nfo), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(importRoot, "SNOS-315", "movie.mkv"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(importRoot, ".avda-stage-owner.json"), []byte("internal"), 0644); err != nil {
		t.Fatal(err)
	}

	listing, err := BrowseMediaDirectory(cfg, "import", "")
	if err != nil {
		t.Fatal(err)
	}
	if listing.Root != "import" || len(listing.Entries) != 1 || listing.Entries[0].Name != "SNOS-315" || listing.Entries[0].Kind != "directory" {
		t.Fatalf("unexpected root listing: %#v", listing)
	}
	listing, err = BrowseMediaDirectory(cfg, "import", "SNOS-315")
	if err != nil {
		t.Fatal(err)
	}
	wantKinds := map[string]string{"cover.jpg": "image", "movie.nfo": "nfo", "movie.mkv": "video"}
	for _, entry := range listing.Entries {
		if wantKinds[entry.Name] != entry.Kind || entry.Path == importRoot {
			t.Errorf("unexpected entry or absolute path leaked: %+v", entry)
		}
		delete(wantKinds, entry.Name)
	}
	if len(wantKinds) != 0 {
		t.Fatalf("missing entries: %v", wantKinds)
	}
	if err := os.Mkdir(filepath.Join(importRoot, "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	empty, err := BrowseMediaDirectory(cfg, "import", "empty")
	if err != nil || len(empty.Entries) != 0 {
		t.Fatalf("empty directory should be browsable: %#v, %v", empty, err)
	}

	image, err := ReadMediaImage(cfg, "import", "SNOS-315/cover.jpg")
	if err != nil || image.ContentType != "image/jpeg" || !bytes.Equal(image.Data, cover) {
		t.Fatalf("image preview = %#v, %v", image, err)
	}
	text, err := ReadMediaNFO(cfg, "import", "SNOS-315/movie.nfo")
	if err != nil || text != nfo {
		t.Fatalf("NFO preview = %q, %v", text, err)
	}
}

func TestMediaBrowserRejectsTraversalAndSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	cfg := Config{ImportRoot: root}
	if err := os.WriteFile(filepath.Join(outside, "secret.nfo"), []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := BrowseMediaDirectory(cfg, "import", "../"); err != ErrMediaPathInvalid {
		t.Fatalf("traversal error = %v", err)
	}
	if _, err := BrowseMediaDirectory(cfg, "import", "outside"); err != ErrMediaEntryNotFound {
		t.Fatalf("symlink traversal error = %v", err)
	}
	if _, err := ReadMediaNFO(cfg, "import", "outside/secret.nfo"); err != ErrMediaEntryNotFound {
		t.Fatalf("symlink file read error = %v", err)
	}
	if _, err := BrowseMediaDirectory(cfg, "library", ""); err != ErrMediaRootUnavailable {
		t.Fatalf("unconfigured root error = %v", err)
	}
	if _, err := BrowseMediaDirectory(cfg, "arbitrary", ""); err != ErrMediaRootInvalid {
		t.Fatalf("unknown root error = %v", err)
	}
}

func TestMediaPreviewTypeSizeAndTextLimits(t *testing.T) {
	root := t.TempDir()
	cfg := Config{ImportRoot: root}
	if err := os.WriteFile(filepath.Join(root, "bad.jpg"), []byte("not an image"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bad.nfo"), []byte{0xff, 0xfe}, 0644); err != nil {
		t.Fatal(err)
	}
	largeImage, err := os.Create(filepath.Join(root, "large.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := largeImage.Truncate(maxImageBytes + 1); err != nil {
		largeImage.Close()
		t.Fatal(err)
	}
	largeImage.Close()
	largeNFO, err := os.Create(filepath.Join(root, "large.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	if err := largeNFO.Truncate(maxNFOBytes + 1); err != nil {
		largeNFO.Close()
		t.Fatal(err)
	}
	largeNFO.Close()
	if _, err := ReadMediaImage(cfg, "import", "bad.jpg"); err != ErrMediaPreviewUnsupported {
		t.Fatalf("invalid image error = %v", err)
	}
	if _, err := ReadMediaImage(cfg, "import", "large.png"); err != ErrMediaPreviewTooLarge {
		t.Fatalf("large image error = %v", err)
	}
	if _, err := ReadMediaNFO(cfg, "import", "bad.nfo"); err != ErrMediaTextInvalid {
		t.Fatalf("invalid NFO text error = %v", err)
	}
	if _, err := ReadMediaNFO(cfg, "import", "large.nfo"); err != ErrMediaPreviewTooLarge {
		t.Fatalf("large NFO error = %v", err)
	}
	if _, err := ReadRemoteImagePreview(context.Background(), "http://127.0.0.1/image.png"); err != ErrRemoteImageUnavailable {
		t.Fatalf("private remote address error = %v", err)
	}
}

func TestNFOPreviewMatchesArchiveSerializer(t *testing.T) {
	md := metadata.Metadata{Number: "SNOS-315", Title: "标题 & 内容", Actors: []string{"演员"}, Genres: []string{"剧情"}}
	preview, err := NFOPreview(md)
	if err != nil {
		t.Fatal(err)
	}
	written, err := makeNFO(md)
	if err != nil || !bytes.Equal(preview, written) {
		t.Fatalf("preview differs from archive serializer: %v", err)
	}
	if _, err := NFOPreview(metadata.Metadata{Number: "SNOS-315"}); err == nil {
		t.Fatal("preview accepted metadata without a title")
	}
}
