package adapters

import (
	"avda/internal/integrations/javdb"
	"avda/internal/metadata"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
			fmt.Fprint(w, `{"data":{"id":"ipx00535","number":"IPX-535","title":"fixture title","provider":"JAV321","runtime":120,"maker":"maker","genres":["genre"],"actors":["葵いぶき"],"preview_images":["https://example.test/shot.jpg"]}}`)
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
	if err != nil || len(cs) != 1 || cs[0].Metadata.Number != "IPX-535" || cs[0].Source.UpstreamID != "ipx00535" || cs[0].Metadata.Runtime != 120 || len(cs[0].Metadata.Actors) != 1 || cs[0].Metadata.Actors[0] != "葵いぶき" {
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

func TestDMMPosterURLTransformationAndFallback(t *testing.T) {
	cases := []struct {
		name     string
		coverURL string
		thumbURL string
		want     string
	}{
		{
			name:     "ipx-535 uses real pl.jpg",
			coverURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
			thumbURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			want:     "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		},
		{
			name:     "ebod-526 awsimgsrc uses real pl.jpg with query",
			coverURL: " https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/ebod00526/ebod00526pl.jpg?v=1 ",
			thumbURL: "https://pics.dmm.co.jp/digital/video/ebod00526/ebod00526ps.jpg",
			want:     "https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/ebod00526/ebod00526pl.jpg?v=1",
		},
		{
			name:     "pl.webp placeholder rejected and falls back to thumb",
			coverURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.webp",
			thumbURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			want:     "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
		},
		{
			name:     "pl.webp in thumb also rejected",
			coverURL: "",
			thumbURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.webp",
			want:     "",
		},
		{
			name:     "empty cover falls back to thumb",
			coverURL: "",
			thumbURL: " https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg ",
			want:     "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
		},
		{
			name:     "non-pl cover falls back to thumb",
			coverURL: "https://pics.dmm.co.jp/mono/movie/adult/ipx535/ipx535pt.jpg",
			thumbURL: "https://pics.dmm.co.jp/mono/movie/adult/ipx535/ipx535ps.jpg",
			want:     "https://pics.dmm.co.jp/mono/movie/adult/ipx535/ipx535ps.jpg",
		},
		{
			name:     "non-dmm host falls back to thumb",
			coverURL: "https://evil.example/digital/video/ipx00535/ipx00535pl.jpg",
			thumbURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			want:     "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
		},
		{
			name:     "http scheme falls back to thumb",
			coverURL: "http://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
			thumbURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			want:     "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
		},
		{
			name:     "userinfo or fragment falls back to thumb",
			coverURL: "https://user@pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg#frag",
			thumbURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			want:     "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
		},
		{
			name:     "thumb with pl.jpg accepted when cover empty",
			coverURL: "",
			thumbURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
			want:     "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := dmmPosterURL(tc.coverURL, tc.thumbURL); got != tc.want {
				t.Fatalf("dmmPosterURL(%q, %q) = %q, want %q", tc.coverURL, tc.thumbURL, got, tc.want)
			}
		})
	}
}

func TestR18DevPosterURLPrefersHighResWithFallback(t *testing.T) {
	cases := []struct {
		name       string
		coverURL   string
		thumbURL   string
		wantCover  string
		wantPoster string
	}{
		{
			name:       "prefers pl.jpg from jacket_full_url",
			coverURL:   "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
			thumbURL:   "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			wantCover:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
			wantPoster: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		},
		{
			name:       "falls back to jacket_thumb_url",
			coverURL:   "https://r18.dev/assets/ipx00535/cover.jpg",
			thumbURL:   "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			wantCover:  "https://r18.dev/assets/ipx00535/cover.jpg",
			wantPoster: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch {
					case strings.Contains(req.URL.Path, "dvd_id=ipx535"):
						return jsonResponse(http.StatusOK, r18Movie{ContentID: "ipx00535", DVDID: "IPX-535"}), nil
					case strings.Contains(req.URL.Path, "combined=ipx00535"):
						return jsonResponse(http.StatusOK, r18Movie{
							ContentID: "ipx00535",
							DVDID:     "IPX-535",
							TitleJA:   "fixture title",
							CoverURL:  tc.coverURL,
							PosterURL: tc.thumbURL,
						}), nil
					default:
						return jsonResponse(http.StatusNotFound, map[string]string{}), nil
					}
				}),
			}
			cs, err := NewR18Dev(client).Lookup(context.Background(), metadata.MetadataQuery{MediaType: "jav", Number: "IPX-535"})
			if err != nil || len(cs) != 1 {
				t.Fatalf("R18Dev.Lookup = (%+v, %v)", cs, err)
			}
			if cs[0].Metadata.CoverURL != tc.wantCover || cs[0].Metadata.PosterURL != tc.wantPoster {
				t.Fatalf("got CoverURL=%q PosterURL=%q, want CoverURL=%q PosterURL=%q",
					cs[0].Metadata.CoverURL, cs[0].Metadata.PosterURL, tc.wantCover, tc.wantPoster)
			}
		})
	}
}

func TestDMMPosterURLPrefersHighResWithFallback(t *testing.T) {
	cases := []struct {
		name       string
		largeURL   string
		mediumURL  string
		wantCover  string
		wantPoster string
	}{
		{
			name:       "prefers pl.jpg from packageImage.largeUrl",
			largeURL:   "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
			mediumURL:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			wantCover:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
			wantPoster: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		},
		{
			name:       "falls back to packageImage.mediumUrl",
			largeURL:   "",
			mediumURL:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			wantCover:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
			wantPoster: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch req.URL.Hostname() {
					case "www.dmm.co.jp":
						htmlBody := `{"detailUrl":"https://video.dmm.co.jp/av/content/?id=ipx00535"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"text/html"}},
							Body:       io.NopCloser(bytes.NewBufferString(htmlBody)),
							Request:    req,
						}, nil
					case "api.video.dmm.co.jp":
						return jsonResponse(http.StatusOK, map[string]any{
							"data": map[string]any{
								"ppvContent": map[string]any{
									"title":             "fixture title",
									"deliveryStartDate": "2020-09-12T00:00:00Z",
									"duration":          7200,
									"packageImage": map[string]string{
										"largeUrl":  tc.largeURL,
										"mediumUrl": tc.mediumURL,
									},
								},
							},
						}), nil
					default:
						return jsonResponse(http.StatusNotFound, map[string]string{}), nil
					}
				}),
			}
			cs, err := NewDMM(client).Lookup(context.Background(), metadata.MetadataQuery{MediaType: "jav", Number: "IPX-535"})
			if err != nil || len(cs) != 1 {
				t.Fatalf("DMM.Lookup = (%+v, %v)", cs, err)
			}
			if cs[0].Metadata.CoverURL != tc.wantCover || cs[0].Metadata.PosterURL != tc.wantPoster {
				t.Fatalf("got CoverURL=%q PosterURL=%q, want CoverURL=%q PosterURL=%q",
					cs[0].Metadata.CoverURL, cs[0].Metadata.PosterURL, tc.wantCover, tc.wantPoster)
			}
		})
	}
}

func TestClassifyPreservesProtocolStatusAndSummary(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantContain []string
	}{
		{
			name:        "json_error_message",
			status:      http.StatusBadRequest,
			body:        `{"error":{"code":400,"message":"invalid provider query for POW-033"}}`,
			wantContain: []string{"400", "invalid provider query for POW-033"},
		},
		{
			name:        "plain_text_body",
			status:      http.StatusUnprocessableEntity,
			body:        "upstream parser failed\nfor POW-033",
			wantContain: []string{"422", "upstream parser failed for POW-033"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := classify(tc.status, "", []byte(tc.body))
			if err.Kind != metadata.Protocol || err.Status != tc.status {
				t.Fatalf("classify = (%s, %d), want (%s, %d)", err.Kind, err.Status, metadata.Protocol, tc.status)
			}
			for _, want := range tc.wantContain {
				if !strings.Contains(err.Message, want) {
					t.Fatalf("error message %q does not contain %q", err.Message, want)
				}
			}
		})
	}
}

func TestMetaTubeLookupPreservesExactAndStreamingCandidates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/movies/search":
			fmt.Fprint(w, `{"data":[
				{"id":"dgcemd00088","number":"DGCEMD-088","title":"Streaming Title","provider":"DMM","cover_url":"https://example.test/dg.jpg"},
				{"id":"cemd00088","number":"CEMD-088","title":"Exact Title","provider":"JavBus","cover_url":"https://example.test/exact.jpg"}
			]}`)
		case "/v1/movies/JavBus/cemd00088":
			fmt.Fprint(w, `{"data":{"id":"cemd00088","number":"CEMD-088","title":"Exact Title","provider":"JavBus","runtime":115}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	mt, err := NewMetaTube(Config{Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mt.Lookup(context.Background(), metadata.MetadataQuery{MediaType: "jav", Number: "CEMD-088"})
	if err != nil {
		t.Fatalf("MetaTube.Lookup error = %v, want nil", err)
	}
	if len(cs) != 2 {
		t.Fatalf("len(candidates) = %d, want 2", len(cs))
	}
	var foundExact bool
	for _, c := range cs {
		if c.ReportedIdentity == "CEMD-088" {
			foundExact = true
			if c.Metadata.Runtime != 115 {
				t.Fatalf("exact candidate did not receive detail runtime: %+v", c)
			}
		}
	}
	if !foundExact {
		t.Fatalf("exact candidate CEMD-088 missing from %+v", cs)
	}
}

func TestMetaTubeLookupDigitPrefixedNumber(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/movies/search":
			if got := r.URL.Query().Get("q"); got != "459TEN-031" {
				t.Fatalf("query q = %q, want 459TEN-031", got)
			}
			fmt.Fprint(w, `{"data":[{"id":"459ten031","number":"459TEN-031","title":"459TEN-031 Title","provider":"JavBus"}]}`)
		case "/v1/movies/JavBus/459ten031":
			fmt.Fprint(w, `{"data":{"id":"459ten031","number":"459TEN-031","title":"459TEN-031 Title","provider":"JavBus","runtime":90}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	mt, err := NewMetaTube(Config{Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mt.Lookup(context.Background(), metadata.MetadataQuery{MediaType: "jav", Number: "459TEN-031"})
	if err != nil || len(cs) != 1 || cs[0].Metadata.Number != "459TEN-031" || cs[0].Metadata.Runtime != 90 {
		t.Fatalf("MetaTube.Lookup(459TEN-031) = (%+v, %v)", cs, err)
	}
}

func TestSelectJavDBExactHit(t *testing.T) {
	sameRelease := []javdb.SearchHit{
		{VideoID: "a", Number: "MIDV-024", Title: "MIDV-024", ReleaseDate: "2022-01-01"},
		{VideoID: "b", Number: "MIDV-024", Title: "MIDV-024 Blu-ray", ReleaseDate: "2022-01-01", Thumbnail: "https://example.com/b.jpg", Actors: []string{"石川澪"}},
	}
	hit, conflict := selectJavDBExactHit(sameRelease)
	if conflict || hit == nil || hit.VideoID != "b" {
		t.Fatalf("same release = (%+v, %v), want hit b without conflict", hit, conflict)
	}

	sameActor := []javdb.SearchHit{
		{VideoID: "a", Number: "MIDV-024", Title: "MIDV-024", ReleaseDate: "2022-01-01", Actors: []string{"石川澪"}, Thumbnail: "https://example.com/a.jpg"},
		{VideoID: "b", Number: "MIDV-024", Title: "MIDV-024 Reissue", ReleaseDate: "2023-01-01", Actors: []string{"石川澪"}},
	}
	hit, conflict = selectJavDBExactHit(sameActor)
	if conflict || hit == nil || hit.VideoID != "a" {
		t.Fatalf("same actor = (%+v, %v), want hit a without conflict", hit, conflict)
	}

	differentWorks := []javdb.SearchHit{
		{VideoID: "a", Number: "SS-054", Title: "Work A", ReleaseDate: "2020-01-01", Actors: []string{"Actor A"}},
		{VideoID: "b", Number: "SS-054", Title: "Work B", ReleaseDate: "2024-06-01", Actors: []string{"Actor B"}},
	}
	hit, conflict = selectJavDBExactHit(differentWorks)
	if !conflict || hit != nil {
		t.Fatalf("different works = (%+v, %v), want conflict", hit, conflict)
	}
}
