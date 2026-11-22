package emby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"avda/internal/integrations/mediaserver"
)

const (
	testKey      = "secret-emby-api-key"
	testPath     = "/mount/演员/SSIS-953/SSIS-953-LTX.strm"
	testInfoJSON = `{"Id":"server-one","ServerName":"Emby Test","Version":"4.10.2.0"}`
)

func TestReadAdapter(t *testing.T) {
	const item = `{"Id":"101","Name":"Test item","Type":"Movie","Path":"` + testPath + `","Overview":"Test overview","People":[{"Name":"Actor One","Type":"Actor"},{"Name":"Director One","Type":"Director"}],"Studios":[{"Name":"Studio One"}],"Genres":["Drama"],"RunTimeTicks":36000000000,"DateCreated":"2026-11-22T12:00:00Z","ProductionYear":2025}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r)
		query := r.URL.Query()
		switch r.URL.Path {
		case "/av/System/Info":
			fmt.Fprint(w, testInfoJSON)
		case "/av/Library/MediaFolders":
			fmt.Fprint(w, `{"Items":[{"Id":"11","Name":"Test library","CollectionType":"movies"}]}`)
		case "/av/Users/user-1/Items/Latest":
			if query.Get("Limit") != "2" || query.Get("GroupItems") != "false" {
				t.Errorf("latest query = %v", query)
			}
			fmt.Fprint(w, `[`+item+`]`)
		case "/av/Items":
			if query.Get("UserId") != "user-1" || query.Get("Recursive") != "true" || !strings.Contains(query.Get("Fields"), "Path") {
				t.Errorf("items query = %v", query)
			}
			switch {
			case query.Get("SearchTerm") == "SSIS-953":
				if query.Get("Limit") != "3" {
					t.Errorf("search query = %v", query)
				}
			case query.Get("ParentId") == "11":
				if query.Get("StartIndex") != "1" || query.Get("IncludeItemTypes") != "Movie" {
					t.Errorf("browse query = %v", query)
				}
			case query.Get("Ids") != "101":
				t.Errorf("unexpected items query = %v", query)
			}
			fmt.Fprint(w, `{"Items":[`+item+`],"TotalRecordCount":2}`)
		case "/av/Items/101/Images/Primary":
			if r.Header.Get("Accept") != "image/*" || query.Get("MaxWidth") != "720" {
				t.Errorf("image request = %v %v", r.Header, query)
			}
			fmt.Fprint(w, "\x89PNG\r\n\x1a\n")
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newTestClient(t, server.URL+"/av/", "user-1")
	ctx := context.Background()
	health, err := client.Health(ctx)
	if err != nil || !health.Connected || health.Status != "connected" || health.ServerName != "Emby Test" || health.Version != "4.10.2.0" {
		t.Fatalf("Health = %+v, %v", health, err)
	}
	libraries, err := client.Libraries(ctx)
	if err != nil || !reflect.DeepEqual(libraries, []mediaserver.Library{{ID: "11", Name: "Test library", CollectionType: "movies"}}) {
		t.Fatalf("Libraries = %+v, %v", libraries, err)
	}
	itemURL := server.URL + "/av/web/index.html#!/item?id=101&serverId=server-one"
	link, err := client.WebItemURL(ctx, "101")
	if err != nil || link != itemURL {
		t.Fatalf("WebItemURL = %q, %v", link, err)
	}
	page, err := client.BrowseLibrary(ctx, "11", "Movie", 1, 2)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].URL != itemURL || page.Items[0].Path != "" || page.Items[0].Number != "SSIS-953" {
		t.Fatalf("BrowseLibrary = %+v, %v", page, err)
	}
	recent, err := client.Recent(ctx, 2)
	if err != nil || len(recent) != 1 || recent[0].URL != itemURL || recent[0].DateCreated == nil {
		t.Fatalf("Recent = %+v, %v", recent, err)
	}
	hits, err := client.Search(ctx, " SSIS-953 ", 3)
	if err != nil || len(hits) != 1 {
		t.Fatalf("Search = %+v, %v", hits, err)
	}
	if hit := hits[0]; hit.Filename != "SSIS-953-LTX.strm" || hit.Number != "SSIS-953" || hit.URL != itemURL ||
		!reflect.DeepEqual(hit.Actors, []string{"Actor One"}) || hit.Director != "Director One" ||
		!reflect.DeepEqual(hit.Studios, []string{"Studio One"}) || hit.RuntimeMinutes != 60 {
		t.Errorf("search hit = %+v", hit)
	}
	mediaPath, err := client.ItemPath(ctx, "101")
	if err != nil || mediaPath != testPath {
		t.Errorf("ItemPath = %q, %v", mediaPath, err)
	}
	image, err := client.PrimaryImage(ctx, "101")
	if err != nil || image.ContentType != "image/png" || len(image.Data) != 8 {
		t.Errorf("PrimaryImage = %+v, %v", image, err)
	}
}

func TestRecentWithoutUserID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r)
		switch r.URL.Path {
		case "/System/Info":
			fmt.Fprint(w, testInfoJSON)
		case "/Items":
			query := r.URL.Query()
			if query.Has("UserId") || query.Get("SortBy") != "DateCreated" || query.Get("SortOrder") != "Descending" || query.Get("Limit") != "50" {
				t.Errorf("recent query = %v", query)
			}
			fmt.Fprint(w, `{"Items":[{"Id":"11","Name":"Example","Type":"Movie"}],"TotalRecordCount":1}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, "")
	ctx := context.Background()
	health, err := client.Health(ctx)
	if err != nil || !health.Connected || health.Status != "user_id_missing" {
		t.Fatalf("Health = %+v, %v", health, err)
	}
	items, err := client.Recent(ctx, 80)
	if err != nil || len(items) != 1 || items[0].ID != "11" {
		t.Fatalf("Recent = %+v, %v", items, err)
	}
}

func TestFindByPathChecksExactCaseSensitivePath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r)
		switch r.URL.Path {
		case "/emby/System/Info/Public":
			fmt.Fprint(w, testInfoJSON)
		case "/emby/Items":
			query := r.URL.Query()
			if query.Get("Fields") != "Path" || query.Get("Recursive") != "true" || query.Get("Limit") != "2" {
				t.Errorf("path query = %v", query)
			}
			if query.Get("Path") == testPath {
				fmt.Fprintf(w, `{"Items":[{"Id":"123","Path":%q}],"TotalRecordCount":1}`, testPath)
				return
			}
			fmt.Fprintf(w, `{"Items":[{"Id":"123","Name":"%s","Path":%q}],"TotalRecordCount":1}`, "SSIS-953-LTX", testPath)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newTestClient(t, server.URL+"/emby/", "")
	ctx := context.Background()
	item, err := client.FindByPath(ctx, "/mount/演员/SSIS-953/./SSIS-953-LTX.strm")
	if err != nil || item == nil || item.ID != "123" || item.Path != "" {
		t.Fatalf("FindByPath = %+v, %v", item, err)
	}
	for _, other := range []string{strings.ToLower(testPath), "/other/SSIS-953-LTX.strm"} {
		item, err := client.FindByPath(ctx, other)
		if err != nil || item != nil {
			t.Errorf("FindByPath(%q) = %+v, %v", other, item, err)
		}
	}
	link, err := client.WebItemURL(ctx, "123")
	if want := server.URL + "/emby/web/index.html#!/item?id=123&serverId=server-one"; err != nil || link != want {
		t.Errorf("WebItemURL = %q, %v, want %q", link, err, want)
	}
}

func TestPrefixDiscoveryNeverRepeatsMutation(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		checkHeaders(t, r)
		switch r.URL.Path {
		case "/proxy/emby/System/Info/Public":
			fmt.Fprint(w, testInfoJSON)
		case "/proxy/emby/Library/Media/Updated":
			var body struct {
				Updates []struct {
					Path       string
					UpdateType mediaserver.ChangeType
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Updates) != 1 ||
				body.Updates[0].Path != testPath || body.Updates[0].UpdateType != mediaserver.ChangeCreated {
				t.Errorf("notification body = %+v, %v", body, err)
			}
			http.Error(w, testKey+testPath, http.StatusNotFound)
		case "/proxy/emby/Items/123/Refresh":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newTestClient(t, server.URL+"/proxy", "")
	ctx := context.Background()
	err := client.NotifyPathUpdated(ctx, testPath, mediaserver.ChangeCreated)
	var remote *mediaserver.Error
	if !errors.As(err, &remote) || remote.StatusCode != http.StatusNotFound || strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), testPath) {
		t.Fatalf("NotifyPathUpdated error = %v", err)
	}
	if err := client.RefreshItem(ctx, "123"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /proxy/System/Info/Public", "GET /proxy/emby/System/Info/Public",
		"POST /proxy/emby/Library/Media/Updated", "POST /proxy/emby/Items/123/Refresh?Recursive=true",
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(requests, want) {
		t.Errorf("requests = %q, want %q", requests, want)
	}
}

func TestRefreshPathChoosesNearestIndexedItemOrLibrary(t *testing.T) {
	for _, test := range []struct {
		name       string
		indexed    string
		refreshID  string
		wantChecks []string
		oldRoute   bool
		outside    bool
	}{
		{name: "indexed item", indexed: testPath, refreshID: "300", wantChecks: []string{testPath}, oldRoute: true},
		{name: "indexed ancestor", indexed: "/mount/演员", refreshID: "300", wantChecks: []string{testPath, "/mount/演员/SSIS-953", "/mount/演员"}},
		{name: "new item", refreshID: "22", wantChecks: []string{testPath, "/mount/演员/SSIS-953", "/mount/演员"}},
		{name: "outside library", outside: true, oldRoute: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			var checkedPaths, refreshed []string
			folders := `[{"ItemId":"11","Locations":["/","/mount/演员/SSIS-953-other"]},{"LibraryId":"22","Locations":["/mount/"]}]`
			if test.outside {
				folders = `[{"ItemId":"11","Locations":["/mount/演员/SSIS-95"]}]`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				checkHeaders(t, r)
				switch r.Method + " " + r.URL.Path {
				case "GET /System/Info/Public":
					fmt.Fprint(w, testInfoJSON)
				case "GET /Library/VirtualFolders":
					if !test.oldRoute {
						w.WriteHeader(http.StatusMethodNotAllowed)
						return
					}
					fmt.Fprint(w, folders)
				case "GET /Library/VirtualFolders/Query":
					if test.oldRoute {
						t.Error("queried both virtual folder routes")
					}
					fmt.Fprint(w, `{"Items":`+folders+`,"TotalRecordCount":2}`)
				case "GET /Items":
					query := r.URL.Query()
					if query.Get("ParentId") != "22" {
						t.Errorf("refresh lookup not scoped to matching library: %v", query)
					}
					candidate := query.Get("Path")
					checkedPaths = append(checkedPaths, candidate)
					if candidate == test.indexed {
						fmt.Fprintf(w, `{"Items":[{"Id":"300","Path":%q}],"TotalRecordCount":1}`, test.indexed)
						return
					}
					fmt.Fprint(w, `{"Items":[],"TotalRecordCount":0}`)
				case "POST /Items/" + test.refreshID + "/Refresh":
					refreshed = append(refreshed, r.URL.RequestURI())
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client := newTestClient(t, server.URL, "")
			err := client.RefreshPath(context.Background(), testPath)
			mu.Lock()
			defer mu.Unlock()
			if test.outside {
				if !errors.Is(err, ErrPathOutsideLibrary) || len(refreshed) != 0 || len(checkedPaths) != 0 {
					t.Fatalf("RefreshPath outside library: err = %v, refreshes = %q, checks = %q", err, refreshed, checkedPaths)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"/Items/" + test.refreshID + "/Refresh?Recursive=true"}; !reflect.DeepEqual(refreshed, want) {
				t.Errorf("refresh requests = %q, want %q", refreshed, want)
			}
			if !reflect.DeepEqual(checkedPaths, test.wantChecks) {
				t.Errorf("checked paths = %q, want %q", checkedPaths, test.wantChecks)
			}
		})
	}
}

func newTestClient(t *testing.T, serverURL, userID string) *Client {
	t.Helper()
	client, err := New(Config{URL: serverURL, APIKey: testKey, UserID: userID})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func checkHeaders(t *testing.T, request *http.Request) {
	t.Helper()
	if request.Header.Get("X-Emby-Token") != testKey {
		t.Error("missing Emby token header")
	}
	auth := request.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "MediaBrowser ") || !strings.Contains(auth, `Token="`+testKey+`"`) {
		t.Error("missing MediaBrowser credentials")
	}
	if strings.Contains(request.URL.String(), testKey) {
		t.Error("credential present in request URL")
	}
}
