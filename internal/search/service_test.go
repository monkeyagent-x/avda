package search

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSearchKeepsSourceFailuresIndependentAndDeduplicatesSelection(t *testing.T) {
	service := New(map[Source]Adapter{
		SourceJavDB: AdapterFunc(func(_ context.Context, query string, limit int) ([]Item, error) {
			if query != "sample-123" || limit != ResultLimit {
				t.Fatalf("adapter received query=%q limit=%d", query, limit)
			}
			return nil, &AdapterError{Status: "challenge", Message: "site challenge"}
		}),
		SourceJellyfin: AdapterFunc(func(_ context.Context, _ string, _ int) ([]Item, error) {
			return []Item{{ID: "item-1", Title: "A title"}}, nil
		}),
	}, time.Second)

	response := service.Search(context.Background(), " sample-123 ", []Source{SourceNotion, SourceJellyfin, SourceJavDB, SourceJellyfin})
	if response.Query != "sample-123" || len(response.Sources) != 3 {
		t.Fatalf("response = %#v", response)
	}
	if response.Sources[0].Source != SourceJavDB || response.Sources[0].Status != "challenge" || response.Sources[0].Error != "site challenge" {
		t.Fatalf("JavDB result = %#v", response.Sources[0])
	}
	if response.Sources[1].Source != SourceJellyfin || response.Sources[1].Status != "ok" || len(response.Sources[1].Items) != 1 {
		t.Fatalf("Jellyfin result = %#v", response.Sources[1])
	}
	if response.Sources[2].Source != SourceNotion || response.Sources[2].Status != "not_configured" {
		t.Fatalf("Notion result = %#v", response.Sources[2])
	}
}

func TestSearchMarksPlainAdapterFailureWithoutDroppingOtherResults(t *testing.T) {
	service := New(map[Source]Adapter{
		SourceJellyfin: AdapterFunc(func(_ context.Context, _ string, _ int) ([]Item, error) {
			return nil, errors.New("Jellyfin unavailable")
		}),
		SourceNotion: AdapterFunc(func(_ context.Context, _ string, _ int) ([]Item, error) {
			return []Item{}, nil
		}),
	}, time.Second)

	response := service.Search(context.Background(), "title", []Source{SourceJellyfin, SourceNotion})
	if response.Sources[0].Status != "error" || response.Sources[0].Error == "" {
		t.Fatalf("failed source = %#v", response.Sources[0])
	}
	if response.Sources[1].Status != "ok" || response.Sources[1].Items == nil {
		t.Fatalf("successful empty source = %#v", response.Sources[1])
	}
}
