package metadata

import "testing"

func BenchmarkNormalizeWildcardRules(b *testing.B) {
	md := Metadata{
		Number:      "SNOS-315",
		Title:       "【数量限定】Special Edition Title with Promo-A1 and Promo-B2",
		Description: "Detailed plot description with Promo-A1, Promo-B2, and extra tags.",
		Director:    "Director X",
		Maker:       "Studio S1",
		Label:       "S1 NO.1 STYLE",
		Series:      "Series One",
		Actors:      []string{"Actor One", "Actor Two", "Actor Three"},
		Genres:      []string{"Drama", "HD", "4K", "Exclusive", "Solo", "Uncensored", "Subtitled"},
	}
	rules := NormalizationRules{
		WordReplacements: []TextReplacement{
			{From: "【????】", To: "", MatchMode: "wildcard"},
			{From: "Promo-??", To: "", MatchMode: "wildcard"},
			{From: "Special?Edition", To: "Edition", MatchMode: "wildcard"},
			{From: "  ", To: " ", MatchMode: "literal"},
		},
		GenreReplacements: []GenreReplacement{
			{From: "HD", To: "High-Def"},
			{From: "Exclusive", To: "Featured"},
		},
		IgnoredGenres:  []string{"Uncensored"},
		FavoriteGenres: []string{"Subtitled", "4K", "High-Def"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = Normalize(md, rules)
	}
}
