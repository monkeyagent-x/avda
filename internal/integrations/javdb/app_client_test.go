package javdb

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"avda/internal/integrations/collection"
	sdkapierror "github.com/FlanChanXwO/javdb-cli/sdk/apierror"
	sdkauth "github.com/FlanChanXwO/javdb-cli/sdk/auth"
	sdkentity "github.com/FlanChanXwO/javdb-cli/sdk/entity"
	sdkjavdb "github.com/FlanChanXwO/javdb-cli/sdk/javdb"
	sdklist "github.com/FlanChanXwO/javdb-cli/sdk/list"
	sdkmovie "github.com/FlanChanXwO/javdb-cli/sdk/movie"
)

type fakeAppSDK struct {
	authed      bool
	inList      bool
	addCalls    int
	removeCalls int
	token       string
}

func (f *fakeAppSDK) CheckAuth(context.Context) error {
	if !f.authed {
		return &sdkapierror.AuthRequired{API: sdkapierror.Error{Action: "Unauthorized", Message: "invalid token"}}
	}
	return nil
}

func (f *fakeAppSDK) FetchCaptcha(context.Context) (sdkauth.LoginCaptcha, error) {
	return sdkauth.LoginCaptcha{Key: "cap-1", Image: []byte("GIF89a"), ExpiresIn: 300 * time.Second}, nil
}

func (f *fakeAppSDK) Login(context.Context, string, string) (string, error) {
	return f.token, nil
}

func (f *fakeAppSDK) LoginWithCaptcha(context.Context, string, string, string, string) (string, error) {
	return f.token, nil
}

func (f *fakeAppSDK) Search(_ context.Context, opt sdkjavdb.SearchQuery) (sdkjavdb.SearchResult, error) {
	if opt.Dimension == "actor" {
		return sdkjavdb.SearchResult{
			Data: map[string]json.RawMessage{
				"actors": json.RawMessage(`[{"id":"act1","name":"Test Actor"}]`),
			},
		}, nil
	}
	return sdkjavdb.SearchResult{
		Data: map[string]json.RawMessage{
			"movies": json.RawMessage(`[{"id":"ZY5eq","number":"SSIS-001","title":"Sample Title","release_date":"2024-01-02","thumb_url":"https://cdn.example.com/thumb.jpg"}]`),
		},
	}, nil
}

func (f *fakeAppSDK) GetMovie(context.Context, string) (sdkmovie.Movie, error) {
	return sdkmovie.Movie{
		ID:     "ZY5eq",
		Number: "SSIS-001",
		Title:  "Sample Title",
		Fields: map[string]any{
			"title":             "Sample Title",
			"release_date":      "2024-01-02",
			"maker_name":        "S1",
			"duration":          120,
			"cover_url":         "https://cdn.example.com/cover.jpg",
			"preview_video_url": "https://cdn.javdb.com/preview/ZY5eq/playlist.m3u8",
			"actors":            []any{map[string]any{"name": "Test Actor"}},
			"tags":              []any{map[string]any{"name": "Drama"}},
			"preview_images":    []any{map[string]any{"large_url": "https://cdn.example.com/p1.jpg"}},
		},
	}, nil
}

func (f *fakeAppSDK) ListEntityMovies(_ context.Context, _ string, _ string, opt sdkjavdb.EntityMoviesQuery) (sdkmovie.Page, error) {
	if opt.Page > 1 {
		return sdkmovie.Page{}, nil
	}
	return sdkmovie.Page{Items: []sdkmovie.Movie{{
		ID:     "ZY5eq",
		Number: "SSIS-001",
		Title:  "Sample Title",
		Fields: map[string]any{"id": "ZY5eq", "number": "SSIS-001", "title": "Sample Title"},
	}}}, nil
}

func (f *fakeAppSDK) AllEntityMovies(context.Context, string, string, sdkjavdb.EntityMoviesQuery, int) ([]sdkmovie.Movie, error) {
	return []sdkmovie.Movie{{
		ID:     "ZY5eq",
		Number: "SSIS-001",
		Title:  "Sample Title",
		Fields: map[string]any{"id": "ZY5eq", "number": "SSIS-001", "title": "Sample Title"},
	}}, nil
}

func (f *fakeAppSDK) ListMyLists(_ context.Context, page, _ int, _ string) (sdklist.Page, error) {
	if page > 1 {
		return sdklist.Page{}, nil
	}
	return sdklist.Page{
		Items: []sdklist.List{{ID: "KP9BO", Name: "Default"}},
	}, nil
}

func (f *fakeAppSDK) ListMovieMemberships(context.Context, string) ([]sdklist.Membership, error) {
	return []sdklist.Membership{
		{ListID: "KP9BO", Name: "Default", HasMovie: f.inList, MovieCount: 10},
	}, nil
}

func (f *fakeAppSDK) AddMovieToList(context.Context, string, string) error {
	f.addCalls++
	f.inList = true
	return nil
}

func (f *fakeAppSDK) RemoveMovieFromList(context.Context, string, string) error {
	f.removeCalls++
	f.inList = false
	return nil
}

func (f *fakeAppSDK) AllCollected(_ context.Context, kind string) ([]sdkentity.Entity, error) {
	if kind == "actors" {
		return []sdkentity.Entity{{ID: "act1", Name: "Test Actor"}}, nil
	}
	return []sdkentity.Entity{{ID: "code1", Name: "SSIS"}}, nil
}

func TestAppTokenModeEndToEnd(t *testing.T) {
	fake := &fakeAppSDK{authed: true, token: "jwt-token-1"}
	m, err := NewSessionManager(0)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetRequestInterval(time.Millisecond)
	m.appFactory = func(host, token string) (appSDKClient, error) {
		return fake, nil
	}

	key := make([]byte, 32)
	var savedBlob []byte
	res, err := m.LoginAppPersisted(context.Background(), "user", "pass", "cap-1", "1234", "", key, func(b []byte) error {
		savedBlob = append([]byte(nil), b...)
		return nil
	})
	if err != nil || res.Status != StatusAuthenticated || len(savedBlob) == 0 {
		t.Fatalf("LoginAppPersisted = %+v, err = %v", res, err)
	}
	if st := m.Status(); !st.Configured || st.Mode != ModeAppToken {
		t.Fatalf("Status = %+v, want configured app_token", st)
	}

	// Restore into a fresh manager.
	m2, err := NewSessionManager(0)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	m2.SetRequestInterval(time.Millisecond)
	m2.appFactory = func(host, token string) (appSDKClient, error) {
		if token != "jwt-token-1" {
			t.Fatalf("restored token = %q, want jwt-token-1", token)
		}
		return fake, nil
	}
	restored, err := m2.RestoreAppToken(context.Background(), savedBlob, key)
	if err != nil || restored.Status != StatusAuthenticated {
		t.Fatalf("RestoreAppToken = %+v, err = %v", restored, err)
	}

	// Search + MovieDetail + Preview URL.
	sp := m2.Search(context.Background(), "SSIS-001")
	if sp.Status != StatusAuthenticated || len(sp.Items) != 1 || sp.Items[0].VideoID != "ZY5eq" {
		t.Fatalf("Search = %+v", sp)
	}
	detail, err := m2.LookupAppMovieDetail(context.Background(), "ZY5eq")
	if err != nil || detail.Studio != "S1" || detail.Runtime != 120 || len(detail.Actors) != 1 {
		t.Fatalf("LookupAppMovieDetail = %+v, err = %v", detail, err)
	}
	preview, err := m2.ResolvePreviewURL(context.Background(), "https://javdb.com/v/ZY5eq/preview_url")
	if err != nil || preview != "https://cdn.javdb.com/preview/ZY5eq/playlist.m3u8" {
		t.Fatalf("ResolvePreviewURL = %q, err = %v", preview, err)
	}

	// Actor works + Collections.
	actors := m2.SearchActors(context.Background(), "Test Actor")
	if len(actors.Actors) != 1 || actors.Actors[0].ID != "act1" {
		t.Fatalf("SearchActors = %+v", actors)
	}
	film, err := m2.ActorFilmography(context.Background(), "act1", "Test Actor")
	if err != nil || len(film.Items) != 1 {
		t.Fatalf("ActorFilmography = %+v, err = %v", film, err)
	}
	provider := NewCollectionProvider(m2)
	entries, err := provider.List(context.Background(), collection.KindActors)
	if err != nil || len(entries) != 1 || entries[0].Name != "Test Actor" {
		t.Fatalf("CollectionProvider.List = %+v, err = %v", entries, err)
	}

	// Lists + Add + Remove with readback.
	ul := m2.UserLists(context.Background())
	if ul.Status != StatusAuthenticated || len(ul.Lists) != 1 || ul.Lists[0].ID != "KP9BO" {
		t.Fatalf("UserLists = %+v", ul)
	}
	addRes := m2.AddToList(context.Background(), "ZY5eq", "KP9BO")
	if addRes.Status != StatusAuthenticated || addRes.Outcome != AddAdded || fake.addCalls != 1 {
		t.Fatalf("AddToList = %+v, addCalls = %d", addRes, fake.addCalls)
	}
	rmRes := m2.RemoveFromList(context.Background(), "ZY5eq", "KP9BO")
	if rmRes.Status != StatusAuthenticated || rmRes.Outcome != RemoveRemoved || fake.removeCalls != 1 {
		t.Fatalf("RemoveFromList = %+v, removeCalls = %d", rmRes, fake.removeCalls)
	}

	// Tampered ciphertext is rejected.
	savedBlob[len(savedBlob)-1] ^= 0xff
	if _, err := m2.RestoreAppToken(context.Background(), savedBlob, key); !errors.Is(err, ErrVaultData) {
		t.Fatalf("tampered RestoreAppToken err = %v, want ErrVaultData", err)
	}
}
