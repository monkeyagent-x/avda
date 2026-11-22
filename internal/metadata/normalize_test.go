package metadata

import (
	"reflect"
	"testing"
)

func TestNormalizeAppliesOrderedWordReplacementsAcrossTextFields(t *testing.T) {
	original := Metadata{
		Number:      "IPX-535",
		Title:       "ABP-535 旧版",
		Description: "旧导演介绍",
		Director:    "旧导演",
		Maker:       "旧片商",
		Label:       "旧厂牌",
		Series:      "旧系列",
		Actors:      []string{"旧演员", "规范演员"},
		Genres:      []string{"剧情"},
	}
	rules := NormalizationRules{WordReplacements: []TextReplacement{
		{From: "AB?-???", To: "标准番号", MatchMode: "wildcard"},
		{From: "旧", To: "新", MatchMode: "exact"},
		{From: "新", To: "规范", MatchMode: "exact"},
	}}

	got, changed := Normalize(original, rules)
	if !changed {
		t.Fatal("Normalize reported no change")
	}
	if got.Number != "IPX-535" || got.Title != "标准番号 规范版" || got.Description != "规范导演介绍" || got.Director != "规范导演" || got.Maker != "规范片商" || got.Label != "规范厂牌" || got.Series != "规范系列" {
		t.Fatalf("text fields were not normalized as configured: %+v", got)
	}
	if !reflect.DeepEqual(got.Actors, []string{"规范演员"}) {
		t.Fatalf("replaced actor names were not deduplicated: %#v", got.Actors)
	}
	if original.Title != "ABP-535 旧版" || !reflect.DeepEqual(original.Actors, []string{"旧演员", "规范演员"}) {
		t.Fatalf("Normalize mutated its input: %+v", original)
	}
}

func TestNormalizeReplacesThenIgnoresGenresAndDeduplicatesCaseInsensitively(t *testing.T) {
	input := Metadata{Genres: []string{"剧情", " drama ", "动作", "Adult", "剧情"}}
	rules := NormalizationRules{
		GenreReplacements: []GenreReplacement{{From: "剧情", To: "Drama"}, {From: "动作", To: "Action"}},
		IgnoredGenres:     []string{" action ", "adult"},
	}

	got, changed := Normalize(input, rules)
	if !changed {
		t.Fatal("Normalize reported no change")
	}
	if want := []string{"Drama"}; !reflect.DeepEqual(got.Genres, want) {
		t.Fatalf("normalized genres = %#v, want %#v", got.Genres, want)
	}
}

func TestNormalizePrioritizesFavoriteGenresAndKeepsOtherOrderStable(t *testing.T) {
	input := Metadata{Genres: []string{"Comedy", "Drama", "Action", "drama", "Unknown"}}
	rules := NormalizationRules{FavoriteGenres: []string{" action ", "DRAMA"}}

	got, changed := Normalize(input, rules)
	if !changed {
		t.Fatal("genre ordering change was not reported")
	}
	if want := []string{"Action", "Drama", "Comedy", "Unknown"}; !reflect.DeepEqual(got.Genres, want) {
		t.Fatalf("genre order = %#v, want %#v", got.Genres, want)
	}
}

func TestNormalizeReportsNoChangeForAlreadyNormalizedMetadata(t *testing.T) {
	input := Metadata{Title: "Title", Actors: []string{"Actor A", "Actor B"}, Genres: []string{"Drama", "Comedy"}}
	got, changed := Normalize(input, NormalizationRules{})
	if changed {
		t.Fatalf("Normalize reported a change for stable metadata: %+v", got)
	}
	if !reflect.DeepEqual(got, input) {
		t.Fatalf("metadata changed without rules: got %+v, want %+v", got, input)
	}
}
