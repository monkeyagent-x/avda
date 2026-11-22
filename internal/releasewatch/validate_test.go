package releasewatch

import (
	"strings"
	"testing"

	"avda/internal/domain"
)

func validSubscription() domain.ReleaseSubscription {
	return domain.ReleaseSubscription{
		Name: "SNOS 新作", TargetType: "number_prefix", TargetValue: "snos", Enabled: true,
		IntervalMinutes: 360, Sources: []domain.ReleaseSource{{
			ID: "source-1", Kind: "rsshub", Provider: "javdb", FeedURL: "http://rsshub.local/javdb/snos",
			PageURL: "https://javdb.com/series/snos", Enabled: true,
		}}, JavDBAddMode: "off",
	}
}

func TestValidateSubscriptionChecksProviderPageForAllSourceKinds(t *testing.T) {
	item := validSubscription()
	if err := ValidateSubscription(item); err != nil {
		t.Fatalf("valid RSSHub subscription rejected: %v", err)
	}
	item.Sources[0].PageURL = "https://example.com/snos"
	if err := ValidateSubscription(item); err == nil || !strings.Contains(err.Error(), "域名") {
		t.Fatalf("expected provider-host mismatch, got %v", err)
	}
	item = validSubscription()
	item.Sources[0].Kind = "direct"
	item.Sources[0].FeedURL = ""
	if err := ValidateSubscription(item); err != nil {
		t.Fatalf("valid direct subscription rejected: %v", err)
	}
}

func TestValidateSubscriptionRequiresJavDBListWhenEnabled(t *testing.T) {
	item := validSubscription()
	item.JavDBAddMode = "automatic"
	if err := ValidateSubscription(item); err == nil || !strings.Contains(err.Error(), "目标清单") {
		t.Fatalf("expected missing JavDB target list to be rejected, got %v", err)
	}
	item.JavDBListID = "list-123"
	if err := ValidateSubscription(item); err != nil {
		t.Fatalf("configured JavDB action rejected: %v", err)
	}
}

func TestIncludeExistingOverridesSubscriptionStartDate(t *testing.T) {
	item := validSubscription()
	item.StartAfter = "2026-10-30T00:00:00Z"
	if !skipBeforeSubscriptionStart(item, "2020-01-01") {
		t.Fatal("old catalog entries should be skipped by default")
	}
	item.IncludeExisting = true
	if skipBeforeSubscriptionStart(item, "2020-01-01") {
		t.Fatal("include_existing must keep older releases in the first scan")
	}
}
