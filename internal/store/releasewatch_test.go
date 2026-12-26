package store

import (
	"testing"
	"time"

	"avda/internal/domain"
)

func TestReleaseWatchUpsertMergesSourcesAndKeepsUserState(t *testing.T) {
	st := openTest(t)
	subscription, err := st.SaveReleaseSubscription(domain.ReleaseSubscription{
		Name: "SNOS 新作", TargetType: "number_prefix", TargetValue: "SNOS", Enabled: true, IntervalMinutes: 360,
		Sources:      []domain.ReleaseSource{{ID: "src-a", Kind: "rsshub", Provider: "javdb", FeedURL: "http://rsshub.local/javdb/snos", PageURL: "https://javdb.com/series/snos", Enabled: true}},
		JavDBAddMode: "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	linkA := domain.ReleaseSourceLink{SourceID: "src-a", Kind: "rsshub", Provider: "javdb", DetailURL: "https://javdb.com/v/123"}
	item, created, err := st.UpsertReleaseItem("javdb:SNOS-123", "SNOS-123", "首个标题", "2026-10-20", "", subscription.ID, "seen", linkA)
	if err != nil || !created {
		t.Fatalf("initial insert: created=%v err=%v", created, err)
	}
	if err := st.SetReleaseItemStatus(item.ID, "ignored"); err != nil {
		t.Fatal(err)
	}
	linkB := domain.ReleaseSourceLink{SourceID: "src-b", Kind: "direct", Provider: "javbus", DetailURL: "https://www.javbus.com/ABCD-123"}
	updated, created, err := st.UpsertReleaseItem("javdb:SNOS-123", "SNOS-123", "更新标题", "2026-10-21", "https://img.example/cover.jpg", "follow-other", "new", linkB)
	if err != nil || created {
		t.Fatalf("duplicate insert: created=%v err=%v", created, err)
	}
	if updated.Status != "ignored" || len(updated.Sources) != 2 || len(updated.SubscriptionIDs) != 2 || updated.Title != "首个标题" {
		t.Fatalf("existing item should retain user state and stable metadata while merging references: %#v", updated)
	}
	if err := st.AddReleaseItemToList("watch-later", item.ID); err != nil {
		t.Fatal(err)
	}
	items, err := st.ListReleaseItems("", "watch-later", 20)
	if err != nil || len(items) != 1 || items[0].ID != item.ID || len(items[0].Lists) != 1 {
		t.Fatalf("list membership: items=%#v err=%v", items, err)
	}
}

func TestReleaseWatchCoverUsesFullImage(t *testing.T) {
	st := openTest(t)
	subscription, err := st.SaveReleaseSubscription(domain.ReleaseSubscription{
		Name: "SNOS 新作", TargetType: "number_prefix", TargetValue: "SNOS", Enabled: true, IntervalMinutes: 360,
		Sources:      []domain.ReleaseSource{{ID: "src-a", Kind: "direct", Provider: "javdb", PageURL: "https://javdb.com/video_codes/SNOS", Enabled: true}},
		JavDBAddMode: "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	link := domain.ReleaseSourceLink{SourceID: "src-a", Kind: "direct", Provider: "javdb", DetailURL: "https://javdb.com/v/bKvRnB"}
	item, _, err := st.UpsertReleaseItem("javdb:SNOS-464", "SNOS-464", "封面", "2026-12-18", "https://tp.mllsh.com/rhe951l4q/small_covers/bk/bKvRnB.jpg", subscription.ID, "new", link)
	if err != nil {
		t.Fatal(err)
	}
	if item.CoverURL != "https://tp.mllsh.com/rhe951l4q/covers/bk/bKvRnB.jpg" {
		t.Fatalf("stored cover = %q", item.CoverURL)
	}
}

func TestReleaseWatchScanCompletesBaselineOnlyAfterSourcesSucceed(t *testing.T) {
	st := openTest(t)
	item, err := st.SaveReleaseSubscription(domain.ReleaseSubscription{
		Name: "女优 A", TargetType: "actress", TargetValue: "123", Enabled: true, IntervalMinutes: 60,
		Sources:      []domain.ReleaseSource{{ID: "src-a", Kind: "direct", Provider: "javdb", PageURL: "https://javdb.com/actors/123", Enabled: true}},
		JavDBAddMode: "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishReleaseSubscriptionScan(item.ID, "读取来源失败", false, false); err != nil {
		t.Fatal(err)
	}
	item, err = st.GetReleaseSubscription(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if item.BaselineComplete || item.LastSuccessAt != "" || item.LastError == "" {
		t.Fatalf("failed source must not complete baseline: %#v", item)
	}
	if err := st.FinishReleaseSubscriptionScan(item.ID, "", true, true); err != nil {
		t.Fatal(err)
	}
	item, err = st.GetReleaseSubscription(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !item.BaselineComplete || item.LastSuccessAt == "" || item.LastError != "" {
		t.Fatalf("successful scan should complete baseline: %#v", item)
	}
	if next, parseErr := time.Parse(time.RFC3339Nano, item.NextScanAt); parseErr != nil || next.Before(time.Now().UTC()) {
		t.Fatalf("next scan is not in the future: %q err=%v", item.NextScanAt, parseErr)
	}
}
