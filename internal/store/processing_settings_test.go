package store

import (
	"reflect"
	"testing"

	"avda/internal/domain"
	"avda/internal/metadata"
)

func TestValidateProcessingSettingsRejectsInvalidNormalizationRules(t *testing.T) {
	tests := []struct {
		name   string
		update func(*domain.ProcessingSettings)
	}{
		{
			name: "empty word source",
			update: func(value *domain.ProcessingSettings) {
				value.Normalization.WordReplacements = []metadata.TextReplacement{{From: "  ", To: "word", MatchMode: "exact"}}
			},
		},
		{
			name: "unsupported word match mode",
			update: func(value *domain.ProcessingSettings) {
				value.Normalization.WordReplacements = []metadata.TextReplacement{{From: "word", To: "term", MatchMode: "regex"}}
			},
		},
		{
			name: "duplicate word rule",
			update: func(value *domain.ProcessingSettings) {
				value.Normalization.WordReplacements = []metadata.TextReplacement{
					{From: "word", To: "term", MatchMode: "exact"},
					{From: "word", To: "phrase", MatchMode: "exact"},
				}
			},
		},
		{
			name: "duplicate genre replacement ignoring case and spaces",
			update: func(value *domain.ProcessingSettings) {
				value.Normalization.GenreReplacements = []metadata.GenreReplacement{
					{From: " Drama ", To: "剧情"},
					{From: "drama", To: "正剧"},
				}
			},
		},
		{
			name: "duplicate ignored genre ignoring case",
			update: func(value *domain.ProcessingSettings) {
				value.Normalization.IgnoredGenres = []string{"Adult", " adult "}
			},
		},
		{
			name: "duplicate favorite genre ignoring case",
			update: func(value *domain.ProcessingSettings) {
				value.FavoriteGenres = []string{"Drama", " drama "}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			settings := DefaultProcessingSettings()
			test.update(&settings)
			if err := ValidateProcessingSettings(settings); err == nil {
				t.Fatal("invalid normalization rules were accepted")
			}
		})
	}
}

func TestProcessingNormalizationRulesPersistInSettings(t *testing.T) {
	s := openTest(t)
	settings, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Processing.Normalization.WordReplacements = []metadata.TextReplacement{{From: "旧词", To: "新词", MatchMode: "exact"}}
	settings.Processing.Normalization.GenreReplacements = []metadata.GenreReplacement{{From: "剧情", To: "Drama"}}
	settings.Processing.Normalization.IgnoredGenres = []string{"Adult"}
	settings.Processing.FavoriteGenres = []string{"Drama", "Action"}
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	saved, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	wantWords := []metadata.TextReplacement{{From: "旧词", To: "新词", MatchMode: "exact"}}
	wantTypes := []metadata.GenreReplacement{{From: "剧情", To: "Drama"}}
	if !reflect.DeepEqual(saved.Processing.Normalization.WordReplacements, wantWords) || !reflect.DeepEqual(saved.Processing.Normalization.GenreReplacements, wantTypes) || !reflect.DeepEqual(saved.Processing.Normalization.IgnoredGenres, []string{"Adult"}) || !reflect.DeepEqual(saved.Processing.FavoriteGenres, []string{"Drama", "Action"}) {
		t.Fatalf("saved processing settings did not persist: %+v", saved.Processing)
	}
}

func TestEmbyOutputTemplatesPersist(t *testing.T) {
	s := openTest(t)
	settings, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Processing.NFOFilename = "movie.nfo"
	settings.Processing.PosterFilename = "poster"
	settings.Processing.CoverFilename = "fanart"
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	saved, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	p := saved.Processing
	if p.NFOFilename != "movie.nfo" || p.PosterFilename != "poster" || p.CoverFilename != "fanart" {
		t.Fatalf("saved Emby output templates changed: %q, %q, %q", p.NFOFilename, p.PosterFilename, p.CoverFilename)
	}
}
