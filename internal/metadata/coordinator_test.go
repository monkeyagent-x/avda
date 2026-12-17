package metadata

import (
	"context"
	"reflect"
	"testing"
)

type fake struct {
	id    string
	cs    []Candidate
	err   error
	calls *int
}

func (f fake) Capabilities() Capabilities  { return Capabilities{ID: f.id} }
func (f fake) Check(context.Context) error { return nil }
func (f fake) Lookup(context.Context, MetadataQuery) ([]Candidate, error) {
	if f.calls != nil {
		*f.calls++
	}
	return f.cs, f.err
}
func candidate(adapter, title string) Candidate {
	return Candidate{RequestedIdentity: "IPX-535", ReportedIdentity: "IPX-535", Source: Source{Adapter: adapter, Upstream: "JAV321"}, Metadata: Metadata{Number: "IPX-535", Title: title}}
}
func TestSelectionMergeLockAndProvenance(t *testing.T) {
	a, b := candidate("metatube", "primary"), candidate("r18dev", "secondary")
	a.Metadata.Actors = []string{"A"}
	b.Metadata.Actors = []string{"Alias A", "B"}
	b.Metadata.Runtime = 120
	ac, bc := 0, 0
	c := Coordinator{Adapters: map[string]Adapter{"metatube": fake{cs: []Candidate{a}, calls: &ac}, "r18dev": fake{cs: []Candidate{b}, calls: &bc}}}
	q := MetadataQuery{Number: "ipx-535"}
	s := Selection{Adapters: []AdapterSelection{{Adapter: "metatube"}}}
	r, err := c.Lookup(context.Background(), q, s)
	if err != nil || ac != 1 || bc != 0 || r.Metadata.Title != "primary" {
		t.Fatalf("single selection: %+v %v", r, err)
	}
	s.Adapters = append(s.Adapters, AdapterSelection{Adapter: "r18dev"})
	s.Overrides = map[string]Override{"title": {Value: "manual", Locked: true}}
	for i := 0; i < 2; i++ {
		r, err = c.Lookup(context.Background(), q, s)
		if err != nil {
			t.Fatal(err)
		}
		if r.Metadata.Title != "manual" || !r.Provenance["title"].Locked || r.Metadata.Runtime != 120 || len(r.Metadata.Actors) != 1 || r.Metadata.Actors[0] != "A" {
			t.Fatalf("merge: %+v", r)
		}
		if len(r.Differences["actors"]) != 2 || len(r.IndependentUpstreams) != 1 {
			t.Fatalf("provenance: %+v", r)
		}
	}
}

func TestCoordinatorAppliesVocabularyAndGenreRulesToMergedMetadata(t *testing.T) {
	source := candidate("metatube", "IPX-535 未规范标题")
	source.Metadata.Genres = []string{"剧情", "动作", "Comedy"}
	coordinator := Coordinator{Adapters: map[string]Adapter{"metatube": fake{cs: []Candidate{source}}}}
	selection := Selection{
		Adapters: []AdapterSelection{{Adapter: "metatube"}},
		Normalization: NormalizationRules{
			WordReplacements:  []TextReplacement{{From: "未规范", To: "标准", MatchMode: "exact"}},
			GenreReplacements: []GenreReplacement{{From: "剧情", To: "Drama"}, {From: "动作", To: "Action"}},
			IgnoredGenres:     []string{"action"},
			FavoriteGenres:    []string{"Drama"},
		},
	}

	result, err := coordinator.Lookup(context.Background(), MetadataQuery{Number: "IPX-535"}, selection)
	if err != nil {
		t.Fatal(err)
	}
	if result.Metadata.Title != "IPX-535 标准标题" {
		t.Fatalf("coordinator did not apply word replacements: %q", result.Metadata.Title)
	}
	if want := []string{"Drama", "Comedy"}; !reflect.DeepEqual(result.Metadata.Genres, want) {
		t.Fatalf("coordinator genres = %#v, want %#v", result.Metadata.Genres, want)
	}
	if len(result.Warnings) == 0 {
		t.Fatal("normalized metadata did not report that vocabulary rules were applied")
	}
	if len(result.Outcomes) != 1 || len(result.Outcomes[0].Candidates) != 1 || result.Outcomes[0].Candidates[0].Metadata.Title != source.Metadata.Title || !reflect.DeepEqual(result.Outcomes[0].Candidates[0].Metadata.Genres, source.Metadata.Genres) {
		t.Fatalf("source candidate was mutated by normalization: %+v", result.Outcomes)
	}
}

func TestPartialFailureAndIdentityBlock(t *testing.T) {
	a := candidate("metatube", "primary")
	c := Coordinator{Adapters: map[string]Adapter{"metatube": fake{cs: []Candidate{a}}, "r18dev": fake{err: NewError(Unavailable, "unavailable", true)}}}
	s := Selection{Adapters: []AdapterSelection{{Adapter: "metatube"}, {Adapter: "r18dev"}}}
	q := MetadataQuery{Number: "IPX-535"}
	r, err := c.Lookup(context.Background(), q, s)
	if err != nil || r.Metadata.Title != "primary" || r.NeedsReview || len(r.Outcomes) != 2 || r.Outcomes[1].Error == nil || r.Outcomes[1].Error.Kind != Unavailable || len(r.Warnings) == 0 {
		t.Fatalf("partial: %+v %v", r, err)
	}
	b := candidate("r18dev", "wrong")
	b.ReportedIdentity = "IPX-534"
	c.Adapters["r18dev"] = fake{cs: []Candidate{b}}
	r, err = c.Lookup(context.Background(), q, s)
	if err != nil || r.Metadata.Title != "" || !r.NeedsReview || len(r.Outcomes[0].Candidates) != 1 {
		t.Fatalf("identity must block: %+v %v", r, err)
	}
	c.Adapters["r18dev"] = fake{err: NewError(IdentityConflict, "upstream identity conflict", false)}
	r, _ = c.Lookup(context.Background(), q, s)
	if r.Metadata.Title != "" {
		t.Fatal("upstream identity conflict merged")
	}
}
func TestIdentityNormalizationIsConservative(t *testing.T) {
	if NormalizeNumber(" ipx-00535 ") != "IPX-00535" {
		t.Fatal("zeros removed")
	}
	q := MetadataQuery{Number: "IPX-535"}
	c := candidate("test", "title")
	c.ReportedIdentity = "ipx00535"
	if ValidateCandidate(q, c) == nil {
		t.Fatal("content ID used as public ID")
	}
}

func TestSameIdentityMultipleCandidatesMergeWithReviewAndDifferentIdentitiesBlock(t *testing.T) {
	q := MetadataQuery{Number: "MIDE-898"}
	javbus := Candidate{
		RequestedIdentity: "MIDE-898",
		ReportedIdentity:  "MIDE-898",
		Source:            Source{Adapter: "metatube", Upstream: "JavBus"},
		Metadata:          Metadata{Number: "MIDE-898", Title: "MIDE-898 JavBus Title"},
	}
	jav321 := Candidate{
		RequestedIdentity: "MIDE-898",
		ReportedIdentity:  "mide-898",
		Source:            Source{Adapter: "metatube", Upstream: "JAV321"},
		Metadata:          Metadata{Number: "MIDE-898", Title: "MIDE-898 JAV321 Title"},
	}
	javdb := Candidate{
		RequestedIdentity: "MIDE-898",
		ReportedIdentity:  "MIDE-898",
		Source:            Source{Adapter: "javdb", Upstream: "JavDB"},
		Metadata:          Metadata{Number: "MIDE-898", Title: "MIDE-898 JavDB Title", Description: "77-char overview"},
	}

	c := Coordinator{Adapters: map[string]Adapter{
		"metatube": fake{cs: []Candidate{javbus, jav321}},
		"javdb":    fake{cs: []Candidate{javdb}},
	}}
	s := Selection{Adapters: []AdapterSelection{{Adapter: "metatube"}, {Adapter: "javdb"}}}
	r, err := c.Lookup(context.Background(), q, s)
	if err != nil {
		t.Fatalf("same-identity lookup error: %v", err)
	}
	if r.Metadata.Title != "MIDE-898 JavBus Title" || r.Metadata.Description != "77-char overview" {
		t.Fatalf("unexpected merged metadata: %+v", r.Metadata)
	}
	if !r.NeedsReview {
		t.Fatal("expected NeedsReview=true for multiple same-identity candidates")
	}
	if len(r.Differences["title"]) != 3 {
		t.Fatalf("expected 3 title alternatives, got %d", len(r.Differences["title"]))
	}

	other := jav321
	other.ReportedIdentity = "MIDE-899"
	other.Metadata.Number = "MIDE-899"
	other.Metadata.Description = "other-number description"
	c.Adapters["metatube"] = fake{cs: []Candidate{javbus, other}}
	mixed, err := c.Lookup(context.Background(), q, s)
	if err != nil {
		t.Fatalf("mixed-identity lookup error: %v", err)
	}
	if mixed.Metadata.Title != "MIDE-898 JavBus Title" || mixed.Metadata.Description != "77-char overview" || !mixed.NeedsReview {
		t.Fatalf("expected exact MIDE-898 metadata with NeedsReview and without MIDE-899 fields, got %+v (NeedsReview=%v)", mixed.Metadata, mixed.NeedsReview)
	}

	c.Adapters["metatube"] = fake{cs: []Candidate{other}}
	blocked, err := c.Lookup(context.Background(), q, s)
	if err != nil {
		t.Fatalf("different-identity lookup error: %v", err)
	}
	if blocked.Metadata.Title != "" || !blocked.NeedsReview {
		t.Fatalf("expected blocked empty metadata with NeedsReview when outcome has no exact match, got %+v (NeedsReview=%v)", blocked.Metadata, blocked.NeedsReview)
	}
}

func TestValidateQueryAllowsDigitPrefixedPublicNumber(t *testing.T) {
	for _, number := range []string{"459TEN-031", "459ten-031", "3DSVR-001", "IPX-535"} {
		if err := ValidateQuery(MetadataQuery{MediaType: "jav", Number: number}); err != nil {
			t.Fatalf("ValidateQuery(%q) = %v, want nil", number, err)
		}
	}
	for _, invalid := range []string{"123-456", "2026-01", "459TEN", "ABC"} {
		if err := ValidateQuery(MetadataQuery{MediaType: "jav", Number: invalid}); err == nil {
			t.Fatalf("ValidateQuery(%q) = nil, want error", invalid)
		}
	}
}

func TestIdentityConflictPreservesCandidatesWithoutAutoMetadata(t *testing.T) {
	cases := []struct {
		requested string
		reported  string
	}{
		{requested: "AP-436", reported: "APAA-436"},
		{requested: "ABP-012", reported: "ABPN-012"},
		{requested: "STAR-886", reported: "STARS-886"},
	}
	for _, tc := range cases {
		t.Run(tc.requested, func(t *testing.T) {
			mismatch := Candidate{
				RequestedIdentity: tc.requested,
				ReportedIdentity:  tc.reported,
				Source:            Source{Adapter: "metatube", Upstream: "JavBus", UpstreamID: tc.reported},
				Metadata:          Metadata{Number: tc.reported, Title: tc.reported + " Title"},
			}
			c := Coordinator{Adapters: map[string]Adapter{"metatube": fake{cs: []Candidate{mismatch}}}}
			r, err := c.Lookup(context.Background(), MetadataQuery{MediaType: "jav", Number: tc.requested}, Selection{
				Adapters: []AdapterSelection{{Adapter: "metatube"}},
			})
			if err != nil {
				t.Fatalf("Lookup error = %v, want nil", err)
			}
			if !r.NeedsReview {
				t.Fatal("expected NeedsReview=true")
			}
			if r.Metadata.Number != "" || r.Metadata.Title != "" {
				t.Fatalf("expected empty auto-merged metadata on identity conflict, got %+v", r.Metadata)
			}
			if len(r.Outcomes) != 1 || len(r.Outcomes[0].Candidates) != 1 || r.Outcomes[0].Candidates[0].ReportedIdentity != tc.reported {
				t.Fatalf("expected mismatched candidate preserved in Outcomes, got %+v", r.Outcomes)
			}
		})
	}
}

func TestExactCandidateSelectedOverStreamingEdition(t *testing.T) {
	exact := Candidate{
		RequestedIdentity: "CEMD-088",
		ReportedIdentity:  "CEMD-088",
		Source:            Source{Adapter: "metatube", Upstream: "JavBus", UpstreamID: "cemd00088"},
		Metadata:          Metadata{Number: "CEMD-088", Title: "CEMD-088 Exact Title"},
	}
	streaming := Candidate{
		RequestedIdentity: "CEMD-088",
		ReportedIdentity:  "DGCEMD-088",
		Source:            Source{Adapter: "metatube", Upstream: "DMM", UpstreamID: "dgcemd00088"},
		Metadata:          Metadata{Number: "DGCEMD-088", Title: "DGCEMD-088 Streaming Title", Description: "streaming-only description"},
	}

	for _, tc := range []struct {
		name string
		cs   []Candidate
	}{
		{name: "exact_first", cs: []Candidate{exact, streaming}},
		{name: "streaming_first", cs: []Candidate{streaming, exact}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Coordinator{Adapters: map[string]Adapter{"metatube": fake{cs: tc.cs}}}
			r, err := c.Lookup(context.Background(), MetadataQuery{MediaType: "jav", Number: "CEMD-088"}, Selection{
				Adapters: []AdapterSelection{{Adapter: "metatube"}},
			})
			if err != nil {
				t.Fatalf("Lookup error = %v", err)
			}
			if r.Metadata.Number != "CEMD-088" || r.Metadata.Title != "CEMD-088 Exact Title" {
				t.Fatalf("expected exact CEMD-088 metadata, got %+v", r.Metadata)
			}
			if r.Metadata.Description != "" {
				t.Fatalf("streaming edition must not fill/overwrite exact metadata, got description=%q", r.Metadata.Description)
			}
			if len(r.Outcomes) != 1 || len(r.Outcomes[0].Candidates) != 2 {
				t.Fatalf("expected both candidates preserved for inspection, got %+v", r.Outcomes)
			}
		})
	}

	t.Run("streaming_only_still_blocks", func(t *testing.T) {
		c := Coordinator{Adapters: map[string]Adapter{"metatube": fake{cs: []Candidate{streaming}}}}
		r, err := c.Lookup(context.Background(), MetadataQuery{MediaType: "jav", Number: "CEMD-088"}, Selection{
			Adapters: []AdapterSelection{{Adapter: "metatube"}},
		})
		if err != nil {
			t.Fatalf("Lookup error = %v", err)
		}
		if r.Metadata.Title != "" || !r.NeedsReview {
			t.Fatalf("expected streaming-only candidate to block auto-merge, got %+v (NeedsReview=%v)", r.Metadata, r.NeedsReview)
		}
	})
}

func TestExactCandidateSelectedWhenWrongPrefixCandidateAlsoReturned(t *testing.T) {
	cases := []struct {
		requested  string
		wrong      string
		exactTitle string
	}{
		{requested: "AP-436", wrong: "APAA-436", exactTitle: "媚薬リモバイ中出し本屋痴漢"},
		{requested: "ABP-012", wrong: "ABPN-012", exactTitle: "あやみ旬果の、エロブラ"},
		{requested: "STAR-886", wrong: "STARS-886", exactTitle: "僕の彼女はおしゃぶりが我慢出来ない学園のアイドル 小倉由菜"},
	}

	for _, tc := range cases {
		t.Run(tc.requested, func(t *testing.T) {
			wrong := Candidate{
				RequestedIdentity: tc.requested,
				ReportedIdentity:  tc.wrong,
				Source:            Source{Adapter: "metatube", Upstream: "JavBus", UpstreamID: tc.wrong},
				Metadata:          Metadata{Number: tc.wrong, Title: tc.wrong + " Wrong Title", Description: "wrong-only description"},
			}
			exact := Candidate{
				RequestedIdentity: tc.requested,
				ReportedIdentity:  tc.requested,
				Source:            Source{Adapter: "metatube", Upstream: "JavBus", UpstreamID: tc.requested},
				Metadata:          Metadata{Number: tc.requested, Title: tc.exactTitle},
			}
			for _, order := range []struct {
				name string
				cs   []Candidate
			}{
				{name: "wrong_first", cs: []Candidate{wrong, exact}},
				{name: "exact_first", cs: []Candidate{exact, wrong}},
			} {
				t.Run(order.name, func(t *testing.T) {
					c := Coordinator{Adapters: map[string]Adapter{"metatube": fake{cs: order.cs}}}
					r, err := c.Lookup(context.Background(), MetadataQuery{MediaType: "jav", Number: tc.requested}, Selection{
						Adapters: []AdapterSelection{{Adapter: "metatube"}},
					})
					if err != nil {
						t.Fatalf("Lookup error = %v", err)
					}
					if r.Metadata.Number != tc.requested || r.Metadata.Title != tc.exactTitle {
						t.Fatalf("expected exact %s metadata (%q), got %+v", tc.requested, tc.exactTitle, r.Metadata)
					}
					if r.Metadata.Description != "" {
						t.Fatalf("wrong prefix candidate must not fill/overwrite exact metadata, got description=%q", r.Metadata.Description)
					}
					if !r.NeedsReview {
						t.Fatal("expected NeedsReview=true when multiple candidates are returned")
					}
					if len(r.Outcomes) != 1 || len(r.Outcomes[0].Candidates) != 2 {
						t.Fatalf("expected both candidates preserved for review, got %+v", r.Outcomes)
					}
				})
			}
		})
	}
}
