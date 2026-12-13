package mediaserver

import (
	"context"
	"slices"
	"testing"
	"time"
)

type scopedStubAdapter struct {
	libraries  []Library
	pages      map[string]LibraryPage
	recentByID map[string][]Item
	searchByID map[string][]SearchHit
	allRecent  []Item
	allSearch  []SearchHit
}

func (s *scopedStubAdapter) Configured() bool     { return true }
func (s *scopedStubAdapter) ConfigStatus() string { return "configured" }
func (s *scopedStubAdapter) Health(context.Context) (Health, error) {
	return Health{Status: "connected", Connected: true}, nil
}
func (s *scopedStubAdapter) Recent(context.Context, int) ([]Item, error) { return s.allRecent, nil }
func (s *scopedStubAdapter) Search(context.Context, string, int) ([]SearchHit, error) {
	return s.allSearch, nil
}
func (s *scopedStubAdapter) Libraries(context.Context) ([]Library, error) { return s.libraries, nil }
func (s *scopedStubAdapter) BrowseLibrary(_ context.Context, libraryID, _ string, _, _ int) (LibraryPage, error) {
	return s.pages[libraryID], nil
}
func (s *scopedStubAdapter) PrimaryImage(context.Context, string) (Image, error) {
	return Image{}, nil
}
func (s *scopedStubAdapter) ItemPath(context.Context, string) (string, error) { return "", nil }
func (s *scopedStubAdapter) NotifyPathUpdated(context.Context, string, ChangeType) error {
	return nil
}
func (s *scopedStubAdapter) FindByPath(context.Context, string) (*Item, error) { return nil, nil }

func (s *scopedStubAdapter) RecentInLibrary(_ context.Context, libraryID string, _ int) ([]Item, error) {
	return s.recentByID[libraryID], nil
}

func (s *scopedStubAdapter) SearchInLibrary(_ context.Context, libraryID, _ string, _ int) ([]SearchHit, error) {
	return s.searchByID[libraryID], nil
}

func TestLibraryFilterValidationAndMatching(t *testing.T) {
	if !(LibraryFilter{}).Valid() {
		t.Fatal("empty filter should be valid")
	}
	if (LibraryFilter{}).Active() {
		t.Fatal("empty filter should not be active")
	}
	if !(LibraryFilter{Mode: "all"}).Normalize().Equal(LibraryFilter{}) {
		t.Fatal("'all' mode should normalize to empty filter")
	}
	if (LibraryFilter{Mode: "bogus"}).Valid() {
		t.Fatal("unknown filter mode should be invalid")
	}
	if (LibraryFilter{Mode: LibraryFilterInclude, LibraryIDs: []string{"bad id"}}).Valid() {
		t.Fatal("library ID with whitespace should be invalid")
	}

	inc := LibraryFilter{Mode: LibraryFilterInclude, LibraryIDs: []string{" adult ", "adult", ""}}.Normalize()
	if !inc.Active() || !slices.Equal(inc.LibraryIDs, []string{"adult"}) {
		t.Fatalf("unexpected normalized include filter: %+v", inc)
	}
	if !inc.Allows("adult") || inc.Allows("movies") {
		t.Fatal("include filter did not allow/deny as expected")
	}

	exc := LibraryFilter{Mode: LibraryFilterExclude, LibraryIDs: []string{"movies", "anime"}}.Normalize()
	if !exc.Active() || exc.Allows("movies") || exc.Allows("anime") || !exc.Allows("adult") {
		t.Fatal("exclude filter did not allow/deny as expected")
	}

	emptyExc := LibraryFilter{Mode: LibraryFilterExclude}
	if emptyExc.Active() {
		t.Fatal("exclude filter with no IDs should not be active")
	}
}

func TestRuntimeAppliesLibraryFilter(t *testing.T) {
	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 2, 10, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 3, 10, 0, 0, 0, time.UTC)

	stub := &scopedStubAdapter{
		libraries: []Library{
			{ID: "lib-adult", Name: "AV"},
			{ID: "lib-movies", Name: "Movies"},
			{ID: "lib-anime", Name: "Anime"},
		},
		pages: map[string]LibraryPage{
			"lib-adult":  {Items: []Item{{ID: "a1", Name: "AV-001"}}, Total: 1},
			"lib-movies": {Items: []Item{{ID: "m1", Name: "Inception"}}, Total: 1},
		},
		recentByID: map[string][]Item{
			"lib-adult":  {{ID: "a1", Name: "AV-001", DateCreated: &t2}},
			"lib-movies": {{ID: "m1", Name: "Inception", DateCreated: &t3}},
			"lib-anime":  {{ID: "n1", Name: "Frieren", DateCreated: &t1}},
		},
		searchByID: map[string][]SearchHit{
			"lib-adult":  {{ID: "a1", Name: "AV-001"}},
			"lib-movies": {{ID: "m1", Name: "Inception"}},
		},
		allRecent: []Item{{ID: "m1", Name: "Inception", DateCreated: &t3}, {ID: "a1", Name: "AV-001", DateCreated: &t2}},
		allSearch: []SearchHit{{ID: "m1", Name: "Inception"}, {ID: "a1", Name: "AV-001"}},
	}

	reg := NewRegistry()
	if err := reg.Register("stub", func(Config) (Adapter, error) { return stub, nil }); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Include mode: only lib-adult
	rt, err := NewRuntime(reg, Config{
		Provider: "stub",
		LibraryFilter: LibraryFilter{
			Mode:       LibraryFilterInclude,
			LibraryIDs: []string{"lib-adult"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	allLibs, err := rt.AllLibraries(ctx)
	if err != nil || len(allLibs) != 3 {
		t.Fatalf("expected 3 unfiltered libraries, got %d (err=%v)", len(allLibs), err)
	}

	libs, err := rt.Libraries(ctx)
	if err != nil || len(libs) != 1 || libs[0].ID != "lib-adult" {
		t.Fatalf("expected only lib-adult, got %+v (err=%v)", libs, err)
	}

	allowedPage, err := rt.BrowseLibrary(ctx, "lib-adult", "Movie", 0, 10)
	if err != nil || allowedPage.Total != 1 || len(allowedPage.Items) != 1 {
		t.Fatalf("expected allowed library items, got %+v (err=%v)", allowedPage, err)
	}

	blockedPage, err := rt.BrowseLibrary(ctx, "lib-movies", "Movie", 0, 10)
	if err != nil || blockedPage.Total != 0 || len(blockedPage.Items) != 0 {
		t.Fatalf("expected empty page for blocked library, got %+v (err=%v)", blockedPage, err)
	}

	recent, err := rt.Recent(ctx, 10)
	if err != nil || len(recent) != 1 || recent[0].ID != "a1" {
		t.Fatalf("expected only lib-adult recent item, got %+v (err=%v)", recent, err)
	}

	hits, err := rt.Search(ctx, "test", 10)
	if err != nil || len(hits) != 1 || hits[0].ID != "a1" {
		t.Fatalf("expected only lib-adult search hit, got %+v (err=%v)", hits, err)
	}

	// Exclude mode: exclude lib-movies -> keeps lib-adult and lib-anime, sorted by DateCreated desc
	if err := rt.Configure(Config{
		Provider: "stub",
		LibraryFilter: LibraryFilter{
			Mode:       LibraryFilterExclude,
			LibraryIDs: []string{"lib-movies"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	libs, err = rt.Libraries(ctx)
	if err != nil || len(libs) != 2 {
		t.Fatalf("expected 2 libraries in exclude mode, got %+v (err=%v)", libs, err)
	}

	recent, err = rt.Recent(ctx, 10)
	if err != nil || len(recent) != 2 || recent[0].ID != "a1" || recent[1].ID != "n1" {
		t.Fatalf("expected sorted recent items [a1, n1], got %+v (err=%v)", recent, err)
	}
}
