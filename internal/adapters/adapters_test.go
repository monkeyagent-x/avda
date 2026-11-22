package adapters

import (
	"avda/internal/metadata"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const mtFixture = `{"data":[{"id":"ipx00535","number":"IPX-535","title":"fixture title","provider":"JAV321","homepage":"https://example.test/movie","cover_url":"https://example.test/cover.jpg","thumb_url":"https://example.test/poster.jpg","score":4.2,"actors":["actor"],"release_date":"2020-09-12T00:00:00Z"}]}`

func TestServiceContracts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("missing auth")
		}
		switch r.URL.Path {
		case "/v1/movies/search":
			if r.URL.Query().Get("q") != "IPX-535" || r.URL.Query().Get("provider") != "JAV321" || r.URL.Query().Get("fallback") != "false" {
				t.Error("search contract")
			}
			fmt.Fprint(w, mtFixture)
		case "/v1/movies/JAV321/ipx00535":
			fmt.Fprint(w, `{"data":{"id":"ipx00535","number":"IPX-535","title":"fixture title","provider":"JAV321","runtime":120,"maker":"maker","genres":["genre"],"preview_images":["https://example.test/shot.jpg"]}}`)
		case "/v1/providers":
			fmt.Fprint(w, `{"data":{"movie_providers":{"JAV321":"https://example.test"}}}`)
		case "/v1/db/version":
			fmt.Fprint(w, `{"data":{"version":"fixture-1"}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	mt, _ := NewMetaTube(Config{Endpoint: server.URL, Token: "fixture-secret", Upstreams: []string{"JAV321"}})
	if err := mt.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	cs, err := mt.Lookup(context.Background(), metadata.MetadataQuery{Number: "IPX-535"})
	if err != nil || len(cs) != 1 || cs[0].Metadata.Number != "IPX-535" || cs[0].Source.UpstreamID != "ipx00535" || cs[0].Metadata.Runtime != 120 {
		t.Fatalf("mapping: %+v %v", cs, err)
	}
}
func TestBoundedResponseCancelTimeoutAndRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/movies/search":
			fmt.Fprint(w, strings.Repeat("x", 129))
		default:
			http.Redirect(w, r, "/elsewhere", 302)
		}
	}))
	defer server.Close()
	a, _ := NewMetaTube(Config{Endpoint: server.URL, MaxResponseBytes: 128, Upstreams: []string{"JAV321"}})
	_, err := a.Lookup(context.Background(), metadata.MetadataQuery{Number: "IPX-535"})
	var e *metadata.Error
	if !errors.As(err, &e) || e.Kind != metadata.Protocol {
		t.Fatal(err)
	}
	if a.Check(context.Background()) == nil {
		t.Fatal("followed redirect")
	}
}
func TestMetaTubeDetailIdentityAndPartialFailure(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/movies/search" {
				fmt.Fprint(w, mtFixture)
				return
			}
			if wrong {
				fmt.Fprint(w, `{"data":{"id":"ipx00535","number":"SSIS-001","title":"wrong","provider":"JAV321"}}`)
			} else {
				w.WriteHeader(503)
			}
		}))
		a, _ := NewMetaTube(Config{Endpoint: server.URL, Upstreams: []string{"JAV321"}})
		cs, err := a.Lookup(context.Background(), metadata.MetadataQuery{Number: "IPX-535"})
		server.Close()
		if wrong {
			var e *metadata.Error
			if !errors.As(err, &e) || e.Kind != metadata.IdentityConflict {
				t.Fatal(err)
			}
		} else if err != nil || len(cs) != 1 || len(cs[0].Warnings) == 0 {
			t.Fatalf("search fallback: %+v %v", cs, err)
		}
	}
}

func TestMetaTubeActorIdentityIncludesProviderAliases(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer actor-secret" {
			t.Error("actor lookup did not send configured authentication")
		}
		switch r.URL.Path {
		case "/v1/actors/search":
			if r.URL.Query().Get("q") != "miru" || r.URL.Query().Get("fallback") != "true" {
				t.Errorf("actor search query = %v", r.URL.Query())
			}
			fmt.Fprint(w, `{"data":[{"id":"actor-17","name":"miru","provider":"JAVDB","homepage":"https://example.test/actors/17"}]}`)
		case "/v1/actors/JAVDB/actor-17":
			if r.URL.Query().Get("lazy") != "true" {
				t.Errorf("actor detail query = %v", r.URL.Query())
			}
			fmt.Fprint(w, `{"data":{"id":"actor-17","name":"坂道みる","provider":"JAVDB","homepage":"https://example.test/actors/17","aliases":["miru","坂道みる"]}}`)
		default:
			t.Errorf("unexpected actor API path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	adapter, err := NewMetaTube(Config{Endpoint: server.URL, Token: "actor-secret"})
	if err != nil {
		t.Fatal(err)
	}
	identities, err := adapter.LookupActorIdentities(context.Background(), "miru")
	if err != nil || len(identities) != 1 {
		t.Fatalf("actor identities = %+v, error = %v", identities, err)
	}
	got := identities[0]
	if got.Name != "坂道みる" || got.Provider != "JAVDB" || got.ID != "actor-17" || got.Homepage != "https://example.test/actors/17" {
		t.Fatalf("actor identity = %+v", got)
	}
	if !actorNameMatches("miru", got.Name, got.Aliases) || !actorNameMatches("坂道みる", got.Name, got.Aliases) {
		t.Fatalf("profile did not associate current and former name: %+v", got)
	}
}

func TestMetaTubeActorIdentityRequiresProfileDetails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/actors/search" {
			fmt.Fprint(w, `{"data":[{"id":"actor-17","name":"miru","provider":"JAVDB"}]}`)
			return
		}
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	adapter, err := NewMetaTube(Config{Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.LookupActorIdentities(context.Background(), "miru"); err == nil {
		t.Fatal("actor lookup accepted search results without the alias profile")
	}
}
