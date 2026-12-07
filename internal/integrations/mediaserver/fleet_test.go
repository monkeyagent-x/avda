package mediaserver

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type mockAdapter struct {
	configured      bool
	configStatus    string
	libraries       []Library
	recentItems     []Item
	searchHits      []SearchHit
	libraryPage     LibraryPage
	itemPathResult  string
	itemURLResult   string
	findByPathItem  *Item
	primaryImage    Image
	health          Health
	recentErr       error
	searchErr       error
	librariesErr    error
	browseErr       error
	primaryImageErr error
	itemPathErr     error
	webItemURLErr   error
	notifyErr       error
	findByPathErr   error
	refreshErr      error
	healthErr       error

	recentCalls        atomic.Int32
	searchCalls        atomic.Int32
	librariesCalls     atomic.Int32
	browseCalls        atomic.Int32
	notifyCalls        atomic.Int32
	refreshCalls       atomic.Int32
	lastNotifyPath     string
	lastNotifyChange   ChangeType
	lastFindByPath     string
	lastRefreshPath    string
	lastItemPathID     string
	lastWebItemURLID   string
	lastPrimaryImageID string
	lastBrowseID       string
}

func (m *mockAdapter) Configured() bool { return m.configured }
func (m *mockAdapter) ConfigStatus() string {
	if m.configStatus != "" {
		return m.configStatus
	}
	if !m.configured {
		return "not_configured"
	}
	return "configured"
}
func (m *mockAdapter) Health(context.Context) (Health, error) {
	if m.healthErr != nil {
		return Health{}, m.healthErr
	}
	if m.health.Status != "" {
		return m.health, nil
	}
	return Health{Status: "connected", Connected: true}, nil
}
func (m *mockAdapter) Recent(ctx context.Context, limit int) ([]Item, error) {
	m.recentCalls.Add(1)
	if m.recentErr != nil {
		return nil, m.recentErr
	}
	return m.recentItems, nil
}
func (m *mockAdapter) Libraries(context.Context) ([]Library, error) {
	m.librariesCalls.Add(1)
	if m.librariesErr != nil {
		return nil, m.librariesErr
	}
	return m.libraries, nil
}
func (m *mockAdapter) BrowseLibrary(ctx context.Context, libID, itemType string, start, limit int) (LibraryPage, error) {
	m.browseCalls.Add(1)
	m.lastBrowseID = libID
	if m.browseErr != nil {
		return LibraryPage{}, m.browseErr
	}
	return m.libraryPage, nil
}
func (m *mockAdapter) PrimaryImage(ctx context.Context, itemID string) (Image, error) {
	m.lastPrimaryImageID = itemID
	if m.primaryImageErr != nil {
		return Image{}, m.primaryImageErr
	}
	if len(m.primaryImage.Data) > 0 {
		return m.primaryImage, nil
	}
	return Image{Data: []byte("img-data"), ContentType: "image/jpeg"}, nil
}
func (m *mockAdapter) Search(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	m.searchCalls.Add(1)
	if m.searchErr != nil {
		return nil, m.searchErr
	}
	return m.searchHits, nil
}
func (m *mockAdapter) NotifyPathUpdated(ctx context.Context, p string, c ChangeType) error {
	m.notifyCalls.Add(1)
	m.lastNotifyPath = p
	m.lastNotifyChange = c
	return m.notifyErr
}
func (m *mockAdapter) FindByPath(ctx context.Context, p string) (*Item, error) {
	m.lastFindByPath = p
	if m.findByPathErr != nil {
		return nil, m.findByPathErr
	}
	return m.findByPathItem, nil
}
func (m *mockAdapter) ItemPath(ctx context.Context, id string) (string, error) {
	m.lastItemPathID = id
	if m.itemPathErr != nil {
		return "", m.itemPathErr
	}
	return m.itemPathResult, nil
}
func (m *mockAdapter) WebItemURL(ctx context.Context, id string) (string, error) {
	m.lastWebItemURLID = id
	if m.webItemURLErr != nil {
		return "", m.webItemURLErr
	}
	return m.itemURLResult, nil
}
func (m *mockAdapter) RefreshPath(ctx context.Context, dir string) error {
	m.refreshCalls.Add(1)
	m.lastRefreshPath = dir
	return m.refreshErr
}

func TestFleetFiltersDisabledInstances(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register("mock", func(Config) (Adapter, error) {
		return &mockAdapter{
			configured: true,
			libraries:  []Library{{ID: "lib1", Name: "Movies"}},
			searchHits: []SearchHit{{ID: "item1", Name: "Video 1", Filename: "video1.strm"}},
		}, nil
	})

	fleet, err := NewFleet(reg, []InstanceConfig{
		{
			ID:      "inst-1",
			Name:    "Server 1",
			Enabled: true,
			Connection: Config{
				Provider: "mock",
				URL:      "http://server1:8096",
			},
		},
		{
			ID:      "inst-2",
			Name:    "Server 2",
			Enabled: false,
			Connection: Config{
				Provider: "mock",
				URL:      "http://server2:8096",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	if !fleet.Configured() {
		t.Fatal("expected fleet to be configured")
	}

	libs, err := fleet.Libraries(context.Background())
	if err != nil {
		t.Fatalf("Libraries error: %v", err)
	}
	if len(libs) != 1 {
		t.Fatalf("expected 1 library from enabled server, got %d", len(libs))
	}
	if libs[0].ServerName != "Server 1" {
		t.Errorf("expected ServerName='Server 1', got %q", libs[0].ServerName)
	}

	hits, err := fleet.Search(context.Background(), "video", 10)
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected 1 search hit, got %d", len(hits))
	}
	wantPrefix := "inst-1:"
	if len(hits[0].ID) <= len(wantPrefix) || hits[0].ID[:len(wantPrefix)] != wantPrefix {
		t.Errorf("expected qualified hit ID starting with %q, got %q", wantPrefix, hits[0].ID)
	}
}

func TestFleetRoutesIndexTargetsByPathMapping(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register("mock", func(Config) (Adapter, error) {
		return &mockAdapter{configured: true}, nil
	})

	dir1 := filepath.Join(t.TempDir(), "lib1")
	dir2 := filepath.Join(t.TempDir(), "lib2")

	fleet, err := NewFleet(reg, []InstanceConfig{
		{
			ID:      "inst-1",
			Name:    "Server 1",
			Enabled: true,
			Connection: Config{
				Provider:    "mock",
				URL:         "http://server1:8096",
				PathMapping: PathMapping{LocalPrefix: dir1, MediaServerPrefix: "/media1"},
			},
		},
		{
			ID:      "inst-2",
			Name:    "Server 2",
			Enabled: true,
			Connection: Config{
				Provider:    "mock",
				URL:         "http://server2:8096",
				PathMapping: PathMapping{LocalPrefix: dir2, MediaServerPrefix: "/media2"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	file1 := filepath.Join(dir1, "movie1.strm")
	file2 := filepath.Join(dir2, "movie2.strm")

	err = fleet.WithIndexTargets([]string{file1, file2}, func(targets []IndexTarget) error {
		if len(targets) != 2 {
			t.Fatalf("expected 2 targets, got %d", len(targets))
		}
		if targets[0].Name != "Server 1" || len(targets[0].Paths) != 1 || targets[0].Paths[0] != file1 {
			t.Errorf("unexpected target 0: %+v", targets[0])
		}
		if targets[1].Name != "Server 2" || len(targets[1].Paths) != 1 || targets[1].Paths[0] != file2 {
			t.Errorf("unexpected target 1: %+v", targets[1])
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithIndexTargets error: %v", err)
	}
}

func TestFleetInstanceCollisionsAndValidation(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register("mock", func(Config) (Adapter, error) {
		return &mockAdapter{configured: true}, nil
	})

	// Duplicate instance ID in constructor
	_, err := NewFleet(reg, []InstanceConfig{
		{ID: "inst-1", Name: "One", Enabled: true, Connection: Config{Provider: "mock"}},
		{ID: "inst-1", Name: "Two", Enabled: true, Connection: Config{Provider: "mock"}},
	})
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate instance ID error, got: %v", err)
	}

	// Invalid instance ID with colon
	_, err = NewFleet(reg, []InstanceConfig{
		{ID: "inst:colon", Name: "Invalid", Enabled: true, Connection: Config{Provider: "mock"}},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid media server instance ID") {
		t.Fatalf("expected invalid instance ID error, got: %v", err)
	}

	// Valid initial fleet
	fleet, err := NewFleet(reg, []InstanceConfig{
		{ID: "default", Name: "Primary", Enabled: true, Connection: Config{Provider: "mock"}},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	// Hot config with duplicate ID should fail and leave initial configuration intact
	err = fleet.ConfigureInstances([]InstanceConfig{
		{ID: "dup", Name: "A", Enabled: true, Connection: Config{Provider: "mock"}},
		{ID: "dup", Name: "B", Enabled: true, Connection: Config{Provider: "mock"}},
	})
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected hot config failure with duplicate error, got: %v", err)
	}

	// Initial fleet still functional
	if !fleet.Configured() {
		t.Fatal("expected fleet to remain configured after rejected hot update")
	}
}

func TestFleetDisabledIsolation(t *testing.T) {
	reg := NewRegistry()
	activeMock := &mockAdapter{
		configured: true,
		libraries:  []Library{{ID: "lib-active", Name: "Active"}},
	}
	disabledMock := &mockAdapter{
		configured: true,
		libraries:  []Library{{ID: "lib-disabled", Name: "Disabled"}},
	}

	_ = reg.Register("mock", func(c Config) (Adapter, error) {
		if c.URL == "http://active:8096" {
			return activeMock, nil
		}
		return disabledMock, nil
	})

	fleet, err := NewFleet(reg, []InstanceConfig{
		{
			ID:      "default",
			Name:    "Active Server",
			Enabled: true,
			Connection: Config{
				Provider: "mock",
				URL:      "http://active:8096",
			},
		},
		{
			ID:      "inst-disabled",
			Name:    "Disabled Server",
			Enabled: false,
			Connection: Config{
				Provider: "mock",
				URL:      "http://disabled:8096",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	ctx := context.Background()

	// Direct calls targeting disabled instance must fail with ErrNotConfigured
	if _, err := fleet.ItemPath(ctx, "inst-disabled:item-1"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("ItemPath on disabled instance expected ErrNotConfigured, got %v", err)
	}
	if _, err := fleet.PrimaryImage(ctx, "inst-disabled:item-1"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("PrimaryImage on disabled instance expected ErrNotConfigured, got %v", err)
	}
	if _, err := fleet.WebItemURL(ctx, "inst-disabled:item-1"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("WebItemURL on disabled instance expected ErrNotConfigured, got %v", err)
	}
	if _, err := fleet.BrowseLibrary(ctx, "inst-disabled:lib-1", "Movie", 0, 10); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("BrowseLibrary on disabled instance expected ErrNotConfigured, got %v", err)
	}
	if _, err := fleet.ImageCacheKey("inst-disabled:item-1"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("ImageCacheKey on disabled instance expected ErrNotConfigured, got %v", err)
	}
	err = fleet.WithImageSource("inst-disabled:item-1", func(key string, fetch func(context.Context) (Image, error)) error {
		return nil
	})
	if !errors.Is(err, ErrNotConfigured) {
		t.Errorf("WithImageSource on disabled instance expected ErrNotConfigured, got %v", err)
	}

	// CheckInstances reports disabled without network calls
	healths := fleet.CheckInstances(ctx)
	if len(healths) != 2 {
		t.Fatalf("expected 2 health entries, got %d", len(healths))
	}
	if healths[0].ID != "default" || healths[0].Status != "connected" {
		t.Errorf("expected default instance to be connected, got %+v", healths[0])
	}
	if healths[1].ID != "inst-disabled" || healths[1].Status != "disabled" || healths[1].Err != nil {
		t.Errorf("expected inst-disabled to report disabled with nil Err, got %+v", healths[1])
	}
	if disabledMock.recentCalls.Load() != 0 {
		t.Fatalf("disabled adapter received %d recent calls", disabledMock.recentCalls.Load())
	}
}

func TestFleetBareLegacyRoutingAndNamespacing(t *testing.T) {
	reg := NewRegistry()
	defaultMock := &mockAdapter{
		configured:     true,
		itemPathResult: "/local/default/path.mp4",
		itemURLResult:  "http://default:8096/web/#!/item?id=item1",
	}
	secondMock := &mockAdapter{
		configured:     true,
		itemPathResult: "/local/second/path.mp4",
		itemURLResult:  "http://second:8096/web/#!/item?id=item1",
	}

	_ = reg.Register("mock", func(c Config) (Adapter, error) {
		if c.URL == "http://default:8096" {
			return defaultMock, nil
		}
		return secondMock, nil
	})

	fleet, err := NewFleet(reg, []InstanceConfig{
		{
			ID:      DefaultInstanceID,
			Name:    "Default Server",
			Enabled: true,
			Connection: Config{
				Provider: "mock",
				URL:      "http://default:8096",
			},
		},
		{
			ID:      "inst-second",
			Name:    "Second Server",
			Enabled: true,
			Connection: Config{
				Provider: "mock",
				URL:      "http://second:8096",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	ctx := context.Background()

	// Bare ID routes to default instance
	p, err := fleet.ItemPath(ctx, "item1")
	if err != nil {
		t.Fatalf("ItemPath bare error: %v", err)
	}
	if p != "/local/default/path.mp4" || defaultMock.lastItemPathID != "item1" {
		t.Errorf("bare item did not route to default instance: path=%q, id=%q", p, defaultMock.lastItemPathID)
	}

	// Qualified ID with default prefix also routes to default instance
	p, err = fleet.ItemPath(ctx, "default:item1")
	if err != nil {
		t.Fatalf("ItemPath default:item1 error: %v", err)
	}
	if p != "/local/default/path.mp4" {
		t.Errorf("default:item1 did not route to default instance: %q", p)
	}

	// Namespaced ID routes to second instance
	p, err = fleet.ItemPath(ctx, "inst-second:item1")
	if err != nil {
		t.Fatalf("ItemPath inst-second:item1 error: %v", err)
	}
	if p != "/local/second/path.mp4" || secondMock.lastItemPathID != "item1" {
		t.Errorf("inst-second item did not route to second instance: path=%q, id=%q", p, secondMock.lastItemPathID)
	}

	// Now recreate fleet WITHOUT default instance
	fleetNoDefault, err := NewFleet(reg, []InstanceConfig{
		{
			ID:      "inst-second",
			Name:    "Second Server",
			Enabled: true,
			Connection: Config{
				Provider: "mock",
				URL:      "http://second:8096",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewFleet without default error: %v", err)
	}
	defer fleetNoDefault.Close()

	// Bare ID with no default instance must return ErrNotConfigured
	_, err = fleetNoDefault.ItemPath(ctx, "item1")
	if !errors.Is(err, ErrNotConfigured) {
		t.Errorf("bare item without default instance expected ErrNotConfigured, got %v", err)
	}
}

func TestFleetPrivatePathSuppression(t *testing.T) {
	reg := NewRegistry()
	now := time.Now()
	_ = reg.Register("mock", func(Config) (Adapter, error) {
		return &mockAdapter{
			configured: true,
			recentItems: []Item{
				{ID: "r1", Name: "Recent 1", Path: "/server/private/movies/r1.mkv", DateCreated: &now},
			},
			searchHits: []SearchHit{
				{ID: "s1", Name: "Search 1", Filename: "/server/private/movies/s1.mkv"},
			},
			libraryPage: LibraryPage{
				Items: []Item{
					{ID: "b1", Name: "Browse 1", Path: "/server/private/movies/b1.mkv"},
				},
				Total: 1,
			},
			findByPathItem: &Item{
				ID:   "f1",
				Name: "Find 1",
				Path: "/server/private/movies/f1.mkv",
			},
		}, nil
	})

	fleet, err := NewFleet(reg, []InstanceConfig{
		{
			ID:      DefaultInstanceID,
			Name:    "Server",
			Enabled: true,
			Connection: Config{
				Provider: "mock",
				URL:      "http://server:8096",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	ctx := context.Background()

	// Recent items must have Path erased
	recent, err := fleet.Recent(ctx, 10)
	if err != nil || len(recent) != 1 {
		t.Fatalf("Recent error or length mismatch: %v, len=%d", err, len(recent))
	}
	if recent[0].Path != "" {
		t.Errorf("Recent item leaked private path: %q", recent[0].Path)
	}

	// Search hits must have Filename reduced to basename
	hits, err := fleet.Search(ctx, "query", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("Search error: %v", err)
	}
	if hits[0].Filename != "s1.mkv" {
		t.Errorf("Search hit leaked directory path: %q", hits[0].Filename)
	}

	// BrowseLibrary must have Path erased
	page, err := fleet.BrowseLibrary(ctx, "lib1", "Movie", 0, 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("BrowseLibrary error: %v", err)
	}
	if page.Items[0].Path != "" {
		t.Errorf("BrowseLibrary item leaked private path: %q", page.Items[0].Path)
	}

	// FindByPath must have Path erased
	found, err := fleet.FindByPath(ctx, "/server/private/movies/f1.mkv")
	if err != nil || found == nil {
		t.Fatalf("FindByPath error: %v", err)
	}
	if found.Path != "" {
		t.Errorf("FindByPath item leaked private path: %q", found.Path)
	}
}

func TestFleetImageCacheKeyAndSource(t *testing.T) {
	reg := NewRegistry()
	imgMock := &mockAdapter{
		configured:   true,
		primaryImage: Image{Data: []byte("img-content"), ContentType: "image/webp"},
	}
	_ = reg.Register("mock", func(Config) (Adapter, error) {
		return imgMock, nil
	})

	fleet, err := NewFleet(reg, []InstanceConfig{
		{
			ID:      DefaultInstanceID,
			Name:    "Server 1",
			Enabled: true,
			Connection: Config{
				Provider: "mock",
				URL:      "http://server1:8096",
			},
		},
		{
			ID:      "inst-2",
			Name:    "Server 2",
			Enabled: true,
			Connection: Config{
				Provider: "mock",
				URL:      "http://server2:8096",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	keyDefault, err := fleet.ImageCacheKey("item100")
	if err != nil {
		t.Fatalf("ImageCacheKey default error: %v", err)
	}
	keyInst2, err := fleet.ImageCacheKey("inst-2:item100")
	if err != nil {
		t.Fatalf("ImageCacheKey inst-2 error: %v", err)
	}
	if keyDefault == keyInst2 {
		t.Fatalf("expected different cache keys for different instances: %q vs %q", keyDefault, keyInst2)
	}

	// Test WithImageSource
	var capturedKey string
	var fetchedImage Image
	err = fleet.WithImageSource("inst-2:item100", func(key string, fetch func(context.Context) (Image, error)) error {
		capturedKey = key
		var fetchErr error
		fetchedImage, fetchErr = fetch(context.Background())
		return fetchErr
	})
	if err != nil {
		t.Fatalf("WithImageSource error: %v", err)
	}
	if capturedKey != keyInst2 {
		t.Errorf("WithImageSource key mismatch: got %q, want %q", capturedKey, keyInst2)
	}
	if string(fetchedImage.Data) != "img-content" || fetchedImage.ContentType != "image/webp" {
		t.Errorf("WithImageSource fetched unexpected image: %+v", fetchedImage)
	}
	if imgMock.lastPrimaryImageID != "item100" {
		t.Errorf("PrimaryImage called with unexpected ID: %q", imgMock.lastPrimaryImageID)
	}
}

func TestFleetCheckInstancesStatuses(t *testing.T) {
	reg := NewRegistry()
	connectedMock := &mockAdapter{configured: true}
	missingUserMock := &mockAdapter{configured: true, configStatus: "user_id_missing"}
	failingMock := &mockAdapter{configured: true, recentErr: errors.New("connection refused")}
	unconfiguredMock := &mockAdapter{configured: false}

	_ = reg.Register("mock", func(c Config) (Adapter, error) {
		switch c.URL {
		case "http://connected":
			return connectedMock, nil
		case "http://missing-user":
			return missingUserMock, nil
		case "http://failing":
			return failingMock, nil
		default:
			return unconfiguredMock, nil
		}
	})

	fleet, err := NewFleet(reg, []InstanceConfig{
		{ID: "inst-conn", Name: "Connected", Enabled: true, Connection: Config{Provider: "mock", URL: "http://connected"}},
		{ID: "inst-user", Name: "Missing User", Enabled: true, Connection: Config{Provider: "mock", URL: "http://missing-user"}},
		{ID: "inst-fail", Name: "Failing", Enabled: true, Connection: Config{Provider: "mock", URL: "http://failing"}},
		{ID: "inst-unconf", Name: "Incomplete", Enabled: true, Connection: Config{Provider: "mock", URL: "http://unconfigured"}},
		{ID: "inst-dis", Name: "Disabled", Enabled: false, Connection: Config{Provider: "mock", URL: "http://disabled"}},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	healths := fleet.CheckInstances(context.Background())
	if len(healths) != 5 {
		t.Fatalf("expected 5 health results, got %d", len(healths))
	}

	wants := []struct {
		id     string
		status string
		hasErr bool
	}{
		{id: "inst-conn", status: "connected", hasErr: false},
		{id: "inst-user", status: "user_id_missing", hasErr: false},
		{id: "inst-fail", status: "error", hasErr: true},
		{id: "inst-unconf", status: "not_configured", hasErr: false},
		{id: "inst-dis", status: "disabled", hasErr: false},
	}

	for i, want := range wants {
		got := healths[i]
		if got.ID != want.id {
			t.Errorf("[%d] ID: got %q, want %q", i, got.ID, want.id)
		}
		if got.Status != want.status {
			t.Errorf("[%d] Status: got %q, want %q", i, got.Status, want.status)
		}
		if (got.Err != nil) != want.hasErr {
			t.Errorf("[%d] Err: got %v, wantErr=%v", i, got.Err, want.hasErr)
		}
	}
}

func TestFleetPartialFailureIsolation(t *testing.T) {
	reg := NewRegistry()
	now := time.Now()
	healthyMock := &mockAdapter{
		configured:  true,
		libraries:   []Library{{ID: "lib1", Name: "Healthy Lib"}},
		recentItems: []Item{{ID: "rec1", Name: "Healthy Item", DateCreated: &now}},
		searchHits:  []SearchHit{{ID: "hit1", Name: "Healthy Hit"}},
	}
	failingMock := &mockAdapter{
		configured:   true,
		librariesErr: errors.New("failed libraries"),
		recentErr:    errors.New("failed recent"),
		searchErr:    errors.New("failed search"),
	}

	_ = reg.Register("mock", func(c Config) (Adapter, error) {
		if c.URL == "http://healthy" {
			return healthyMock, nil
		}
		return failingMock, nil
	})

	fleet, err := NewFleet(reg, []InstanceConfig{
		{ID: "inst-fail", Name: "Failing", Enabled: true, Connection: Config{Provider: "mock", URL: "http://failing"}},
		{ID: "inst-ok", Name: "Healthy", Enabled: true, Connection: Config{Provider: "mock", URL: "http://healthy"}},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}
	defer fleet.Close()

	ctx := context.Background()

	// Libraries should succeed despite failing instance
	libs, err := fleet.Libraries(ctx)
	if err != nil {
		t.Fatalf("Libraries expected success via partial isolation, got %v", err)
	}
	if len(libs) != 1 || libs[0].ServerName != "Healthy" {
		t.Errorf("unexpected libraries: %+v", libs)
	}

	// Recent should succeed
	rec, err := fleet.Recent(ctx, 10)
	if err != nil {
		t.Fatalf("Recent expected success via partial isolation, got %v", err)
	}
	if len(rec) != 1 || rec[0].ID != "inst-ok:rec1" {
		t.Errorf("unexpected recent items: %+v", rec)
	}

	// Search should succeed
	hits, err := fleet.Search(ctx, "query", 10)
	if err != nil {
		t.Fatalf("Search expected success via partial isolation, got %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "inst-ok:hit1" {
		t.Errorf("unexpected search hits: %+v", hits)
	}
}

func TestFleetCloseSafety(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register("mock", func(Config) (Adapter, error) {
		return &mockAdapter{configured: true}, nil
	})

	fleet, err := NewFleet(reg, []InstanceConfig{
		{ID: "default", Name: "Main", Enabled: true, Connection: Config{Provider: "mock"}},
	})
	if err != nil {
		t.Fatalf("NewFleet error: %v", err)
	}

	fleet.Close()

	ctx := context.Background()
	if _, err := fleet.Libraries(ctx); !errors.Is(err, ErrRuntimeClosed) {
		t.Errorf("Libraries on closed fleet expected ErrRuntimeClosed, got %v", err)
	}
	if _, err := fleet.ItemPath(ctx, "item1"); !errors.Is(err, ErrRuntimeClosed) {
		t.Errorf("ItemPath on closed fleet expected ErrRuntimeClosed, got %v", err)
	}
	if err := fleet.ConfigureInstances(nil); !errors.Is(err, ErrRuntimeClosed) {
		t.Errorf("ConfigureInstances on closed fleet expected ErrRuntimeClosed, got %v", err)
	}
}
