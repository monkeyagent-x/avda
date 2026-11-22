package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"avda/internal/domain"
)

var ErrReleaseWatchNotFound = errors.New("release watch record not found")

func (s *Store) EnsureDefaultReleaseList() error {
	now := stamp()
	_, err := s.db.Exec(`INSERT OR IGNORE INTO release_lists(id,name,created_at,updated_at) VALUES('watch-later','稍后看看',?,?)`, now, now)
	return err
}

func (s *Store) ListReleaseSubscriptions() ([]domain.ReleaseSubscription, error) {
	rows, err := s.db.Query(`SELECT id,external_provider,external_type,external_id,workflow_id,name,target_type,target_value,enabled,interval_minutes,include_existing,baseline_complete,sources_json,avda_list_id,javdb_list_id,javdb_add_mode,start_after,last_checked_at,last_success_at,next_scan_at,last_error,created_at,updated_at
		FROM release_subscriptions ORDER BY enabled DESC,updated_at DESC,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ReleaseSubscription, 0)
	for rows.Next() {
		item, scanErr := scanReleaseSubscription(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetReleaseSubscription(id string) (domain.ReleaseSubscription, error) {
	item, err := scanReleaseSubscription(s.db.QueryRow(`SELECT id,external_provider,external_type,external_id,workflow_id,name,target_type,target_value,enabled,interval_minutes,include_existing,baseline_complete,sources_json,avda_list_id,javdb_list_id,javdb_add_mode,start_after,last_checked_at,last_success_at,next_scan_at,last_error,created_at,updated_at
		FROM release_subscriptions WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return item, ErrReleaseWatchNotFound
	}
	return item, err
}

func scanReleaseSubscription(row interface{ Scan(...any) error }) (domain.ReleaseSubscription, error) {
	var item domain.ReleaseSubscription
	var enabled, includeExisting, baselineComplete int
	var sources string
	err := row.Scan(&item.ID, &item.ExternalProvider, &item.ExternalType, &item.ExternalID, &item.WorkflowID, &item.Name, &item.TargetType, &item.TargetValue, &enabled, &item.IntervalMinutes, &includeExisting, &baselineComplete, &sources, &item.AVDAListID, &item.JavDBListID, &item.JavDBAddMode, &item.StartAfter, &item.LastCheckedAt, &item.LastSuccessAt, &item.NextScanAt, &item.LastError, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return item, err
	}
	item.Enabled = enabled != 0
	item.IncludeExisting = includeExisting != 0
	item.BaselineComplete = baselineComplete != 0
	if err = json.Unmarshal([]byte(sources), &item.Sources); err != nil {
		return item, err
	}
	if item.Sources == nil {
		item.Sources = []domain.ReleaseSource{}
	}
	return item, nil
}

func (s *Store) SaveReleaseSubscription(item domain.ReleaseSubscription) (domain.ReleaseSubscription, error) {
	item.ID = strings.TrimSpace(item.ID)
	item.ExternalProvider = strings.ToLower(strings.TrimSpace(item.ExternalProvider))
	item.ExternalType = strings.ToLower(strings.TrimSpace(item.ExternalType))
	item.ExternalID = strings.TrimSpace(item.ExternalID)
	item.WorkflowID = strings.TrimSpace(item.WorkflowID)
	item.Name = strings.TrimSpace(item.Name)
	item.TargetValue = strings.TrimSpace(item.TargetValue)
	item.AVDAListID = strings.TrimSpace(item.AVDAListID)
	item.JavDBListID = strings.TrimSpace(item.JavDBListID)
	if item.Name == "" || len(item.Name) > 120 || item.TargetValue == "" || len(item.TargetValue) > 512 || len(item.Sources) == 0 || len(item.Sources) > 8 {
		return domain.ReleaseSubscription{}, fmt.Errorf("%w: missing or oversized release subscription fields", ErrInvalidWorkflow)
	}
	if item.TargetType != "number_prefix" && item.TargetType != "actress" && item.TargetType != "series" {
		return domain.ReleaseSubscription{}, fmt.Errorf("%w: invalid target type", ErrInvalidWorkflow)
	}
	if item.ExternalProvider != "" || item.ExternalType != "" || item.ExternalID != "" {
		if item.ExternalProvider == "" || item.ExternalType == "" || item.ExternalID == "" || len(item.ExternalProvider) > 64 || len(item.ExternalType) > 64 || len(item.ExternalID) > 128 {
			return domain.ReleaseSubscription{}, fmt.Errorf("%w: invalid external collection identity", ErrInvalidWorkflow)
		}
		for _, r := range item.ExternalProvider + item.ExternalType + item.ExternalID {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				return domain.ReleaseSubscription{}, fmt.Errorf("%w: invalid external collection identity", ErrInvalidWorkflow)
			}
		}
	}
	if item.IntervalMinutes < 15 || item.IntervalMinutes > 10080 {
		return domain.ReleaseSubscription{}, fmt.Errorf("%w: scan interval must be between 15 minutes and 7 days", ErrInvalidWorkflow)
	}
	if item.JavDBAddMode == "" {
		item.JavDBAddMode = "manual"
	}
	if item.JavDBAddMode != "off" && item.JavDBAddMode != "manual" && item.JavDBAddMode != "automatic" {
		return domain.ReleaseSubscription{}, fmt.Errorf("%w: invalid JavDB action mode", ErrInvalidWorkflow)
	}
	if item.JavDBAddMode != "off" && item.JavDBListID == "" {
		item.JavDBAddMode = "off"
	}
	if item.WorkflowID != "" {
		workflow, workflowErr := s.GetWorkflow(item.WorkflowID)
		if workflowErr != nil || workflow.Trigger != "release_watch" {
			return domain.ReleaseSubscription{}, fmt.Errorf("%w: selected workflow is unavailable for release subscriptions", ErrInvalidWorkflow)
		}
		if !workflow.Enabled {
			previous, previousErr := s.GetReleaseSubscription(item.ID)
			if item.ID == "" || previousErr != nil || previous.WorkflowID != item.WorkflowID {
				return domain.ReleaseSubscription{}, fmt.Errorf("%w: selected workflow is disabled", ErrInvalidWorkflow)
			}
		}
		// Actions now belong to the workflow. Clear legacy subscription-level
		// writes so a discovery can never run the same action twice.
		item.AVDAListID = ""
		item.JavDBListID = ""
		item.JavDBAddMode = "off"
	}
	if item.Enabled && len(item.Sources) == 0 {
		return domain.ReleaseSubscription{}, fmt.Errorf("%w: enabled subscriptions need a source", ErrInvalidWorkflow)
	}
	for i := range item.Sources {
		source := &item.Sources[i]
		source.ID = strings.TrimSpace(source.ID)
		source.Kind = strings.TrimSpace(source.Kind)
		source.Provider = strings.TrimSpace(source.Provider)
		source.FeedURL = strings.TrimSpace(source.FeedURL)
		source.PageURL = strings.TrimSpace(source.PageURL)
		if source.ID == "" || len(source.ID) > 80 || source.PageURL == "" || len(source.PageURL) > 2048 {
			return domain.ReleaseSubscription{}, fmt.Errorf("%w: invalid release source", ErrInvalidWorkflow)
		}
		if source.Kind == "rsshub" && (source.FeedURL == "" || len(source.FeedURL) > 2048) || source.Kind == "direct" && source.Provider == "" || source.Kind != "rsshub" && source.Kind != "direct" {
			return domain.ReleaseSubscription{}, fmt.Errorf("%w: invalid release source configuration", ErrInvalidWorkflow)
		}
	}
	if item.Sources == nil {
		item.Sources = []domain.ReleaseSource{}
	}
	raw, err := json.Marshal(item.Sources)
	if err != nil {
		return domain.ReleaseSubscription{}, err
	}
	now := stamp()
	if item.ID == "" {
		item.ID, err = newWorkflowID("follow-")
		if err != nil {
			return domain.ReleaseSubscription{}, err
		}
		item.CreatedAt = now
		item.NextScanAt = now
		if strings.TrimSpace(item.StartAfter) == "" {
			item.StartAfter = now
		}
	} else {
		previous, getErr := s.GetReleaseSubscription(item.ID)
		if getErr != nil {
			return domain.ReleaseSubscription{}, getErr
		}
		if item.ExternalProvider == "" && item.ExternalType == "" && item.ExternalID == "" {
			item.ExternalProvider = previous.ExternalProvider
			item.ExternalType = previous.ExternalType
			item.ExternalID = previous.ExternalID
		}
		item.CreatedAt = previous.CreatedAt
		item.LastCheckedAt = previous.LastCheckedAt
		item.LastSuccessAt = previous.LastSuccessAt
		item.LastError = previous.LastError
		item.NextScanAt = now
		item.BaselineComplete = previous.BaselineComplete
	}
	item.UpdatedAt = now
	_, err = s.db.Exec(`INSERT INTO release_subscriptions(id,external_provider,external_type,external_id,workflow_id,name,target_type,target_value,enabled,interval_minutes,include_existing,baseline_complete,sources_json,avda_list_id,javdb_list_id,javdb_add_mode,start_after,last_checked_at,last_success_at,next_scan_at,last_error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET external_provider=excluded.external_provider,external_type=excluded.external_type,external_id=excluded.external_id,workflow_id=excluded.workflow_id,name=excluded.name,target_type=excluded.target_type,target_value=excluded.target_value,enabled=excluded.enabled,interval_minutes=excluded.interval_minutes,include_existing=excluded.include_existing,baseline_complete=excluded.baseline_complete,sources_json=excluded.sources_json,avda_list_id=excluded.avda_list_id,javdb_list_id=excluded.javdb_list_id,javdb_add_mode=excluded.javdb_add_mode,start_after=excluded.start_after,next_scan_at=excluded.next_scan_at,last_error='',updated_at=excluded.updated_at`,
		item.ID, item.ExternalProvider, item.ExternalType, item.ExternalID, item.WorkflowID, item.Name, item.TargetType, item.TargetValue, item.Enabled, item.IntervalMinutes, item.IncludeExisting, item.BaselineComplete, string(raw), item.AVDAListID, item.JavDBListID, item.JavDBAddMode, item.StartAfter, item.LastCheckedAt, item.LastSuccessAt, item.NextScanAt, item.LastError, item.CreatedAt, item.UpdatedAt)
	if err != nil {
		return domain.ReleaseSubscription{}, err
	}
	return item, nil
}

func (s *Store) DeleteReleaseSubscription(id string) error {
	result, err := s.db.Exec(`DELETE FROM release_subscriptions WHERE id=?`, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return ErrReleaseWatchNotFound
	}
	return err
}

func (s *Store) DueReleaseSubscriptions(now time.Time, limit int) ([]domain.ReleaseSubscription, error) {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id,external_provider,external_type,external_id,workflow_id,name,target_type,target_value,enabled,interval_minutes,include_existing,baseline_complete,sources_json,avda_list_id,javdb_list_id,javdb_add_mode,start_after,last_checked_at,last_success_at,next_scan_at,last_error,created_at,updated_at
		FROM release_subscriptions WHERE enabled=1 AND (next_scan_at='' OR next_scan_at<=?) ORDER BY next_scan_at,id LIMIT ?`, now.UTC().Format(time.RFC3339Nano), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ReleaseSubscription, 0)
	for rows.Next() {
		item, scanErr := scanReleaseSubscription(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) FinishReleaseSubscriptionScan(id string, scanErr string, anySourceSucceeded, allSourcesSucceeded bool) error {
	now := time.Now().UTC()
	nowStamp := now.Format(time.RFC3339Nano)
	item, err := s.GetReleaseSubscription(id)
	if err != nil {
		return err
	}
	next := now.Add(time.Duration(item.IntervalMinutes) * time.Minute).Format(time.RFC3339Nano)
	if len(scanErr) > 500 {
		scanErr = scanErr[:500]
	}
	_, err = s.db.Exec(`UPDATE release_subscriptions SET last_checked_at=?,last_success_at=CASE WHEN ? THEN ? ELSE last_success_at END,next_scan_at=?,last_error=?,baseline_complete=CASE WHEN ? THEN 1 ELSE baseline_complete END,updated_at=? WHERE id=?`, nowStamp, anySourceSucceeded, nowStamp, next, scanErr, allSourcesSucceeded, nowStamp, id)
	return err
}

func (s *Store) UpsertReleaseItem(identityKey, number, title, releaseDate, coverURL, subscriptionID, initialStatus string, source domain.ReleaseSourceLink) (domain.ReleaseItem, bool, error) {
	return s.UpsertReleaseItemWithActors(identityKey, number, title, releaseDate, coverURL, nil, subscriptionID, initialStatus, source)
}

func (s *Store) UpsertReleaseItemWithActors(identityKey, number, title, releaseDate, coverURL string, actors []string, subscriptionID, initialStatus string, source domain.ReleaseSourceLink) (domain.ReleaseItem, bool, error) {
	identityKey = strings.TrimSpace(identityKey)
	title = strings.TrimSpace(title)
	coverURL = preferOriginalJavDBCoverURL(source.Provider, coverURL)
	if identityKey == "" || title == "" || len(identityKey) > 512 || len(title) > 1024 {
		return domain.ReleaseItem{}, false, fmt.Errorf("%w: invalid release item", ErrInvalidWorkflow)
	}
	now := stamp()
	source.SeenAt = now
	if source.DetailURL == "" {
		source.DetailURL = source.FeedURL
	}
	if source.DetailURL == "" {
		return domain.ReleaseItem{}, false, fmt.Errorf("%w: release item has no source link", ErrInvalidWorkflow)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return domain.ReleaseItem{}, false, err
	}
	defer tx.Rollback()
	itemID, err := newWorkflowID("release-")
	if err != nil {
		return domain.ReleaseItem{}, false, err
	}
	if initialStatus != "seen" {
		initialStatus = "new"
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO release_items(id,identity_key,number,title,release_date,cover_url,actors_json,status,sources_json,subscription_ids_json,first_seen_at,last_seen_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,'[]','[]',?,?,?)`, itemID, identityKey, strings.ToUpper(strings.TrimSpace(number)), title, strings.TrimSpace(releaseDate), strings.TrimSpace(coverURL), "[]", initialStatus, now, now, now)
	if err != nil {
		return domain.ReleaseItem{}, false, err
	}
	var created int
	if err = tx.QueryRow(`SELECT changes()`).Scan(&created); err != nil {
		return domain.ReleaseItem{}, false, err
	}
	var sourcesJSON, subscriptionsJSON, actorsJSON, existingCoverURL string
	if err = tx.QueryRow(`SELECT id,sources_json,subscription_ids_json,actors_json,cover_url FROM release_items WHERE identity_key=?`, identityKey).Scan(&itemID, &sourcesJSON, &subscriptionsJSON, &actorsJSON, &existingCoverURL); err != nil {
		return domain.ReleaseItem{}, false, err
	}
	var sources []domain.ReleaseSourceLink
	var subscriptions []string
	var existingActors []string
	_ = json.Unmarshal([]byte(sourcesJSON), &sources)
	_ = json.Unmarshal([]byte(subscriptionsJSON), &subscriptions)
	_ = json.Unmarshal([]byte(actorsJSON), &existingActors)
	existingCoverURL = preferOriginalJavDBCoverURL(source.Provider, existingCoverURL)
	if sources == nil {
		sources = []domain.ReleaseSourceLink{}
	}
	if subscriptions == nil {
		subscriptions = []string{}
	}
	actors = mergeReleaseActors(existingActors, actors)
	foundSource := false
	for i := range sources {
		if sources[i].SourceID == source.SourceID && sources[i].DetailURL == source.DetailURL {
			sources[i] = source
			foundSource = true
			break
		}
	}
	if !foundSource {
		sources = append(sources, source)
	}
	if subscriptionID != "" && !containsString(subscriptions, subscriptionID) {
		subscriptions = append(subscriptions, subscriptionID)
	}
	coverURLToSave := existingCoverURL
	if coverURLToSave == "" || foundSource && strings.TrimSpace(coverURL) != "" {
		coverURLToSave = strings.TrimSpace(coverURL)
	}
	sourceRaw, _ := json.Marshal(sources)
	subRaw, _ := json.Marshal(subscriptions)
	actorRaw, _ := json.Marshal(actors)
	_, err = tx.Exec(`UPDATE release_items SET number=CASE WHEN number='' THEN ? ELSE number END,title=CASE WHEN title='' THEN ? ELSE title END,release_date=CASE WHEN release_date='' THEN ? ELSE release_date END,cover_url=?,actors_json=?,sources_json=?,subscription_ids_json=?,last_seen_at=?,updated_at=? WHERE id=?`, strings.ToUpper(strings.TrimSpace(number)), title, strings.TrimSpace(releaseDate), coverURLToSave, string(actorRaw), string(sourceRaw), string(subRaw), now, now, itemID)
	if err != nil {
		return domain.ReleaseItem{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return domain.ReleaseItem{}, false, err
	}
	item, err := s.GetReleaseItem(itemID)
	return item, created > 0, err
}

func preferOriginalJavDBCoverURL(provider, raw string) string {
	if !strings.EqualFold(strings.TrimSpace(provider), "javdb") {
		return strings.TrimSpace(raw)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return strings.TrimSpace(raw)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if (host == "javdb.com" || strings.HasSuffix(host, ".javdb.com")) && (strings.HasPrefix(strings.ToLower(u.Path), "/actors/") || strings.HasPrefix(strings.ToLower(u.Path), "/actresses/") || strings.HasPrefix(strings.ToLower(u.Path), "/actress/")) {
		return ""
	}
	if host != "jdbstatic.com" && !strings.HasSuffix(host, ".jdbstatic.com") {
		return strings.TrimSpace(raw)
	}
	path := strings.ToLower(u.Path)
	if index := strings.Index(path, "/thumbs/"); index >= 0 {
		u.Path = u.Path[:index] + strings.Replace(u.Path[index:], "/thumbs/", "/covers/", 1)
		u.RawPath = ""
		return u.String()
	}
	return strings.TrimSpace(raw)
}

func mergeReleaseActors(existing, incoming []string) []string {
	merged := make([]string, 0, len(existing)+len(incoming))
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	for _, value := range append(append([]string(nil), existing...), incoming...) {
		name := strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
		if name == "" || len(name) > 120 || len(merged) >= 20 {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, name)
	}
	return merged
}

func (s *Store) UpdateReleaseItemMedia(id string, gallery []domain.ReleasePreviewImage, links []domain.ReleaseMediaLink, actors []string, checkedAt string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var galleryJSON, linksJSON, actorsJSON string
	if err = tx.QueryRow(`SELECT gallery_json,media_links_json,actors_json FROM release_items WHERE id=?`, id).Scan(&galleryJSON, &linksJSON, &actorsJSON); errors.Is(err, sql.ErrNoRows) {
		return ErrReleaseWatchNotFound
	} else if err != nil {
		return err
	}
	var existingGallery []domain.ReleasePreviewImage
	var existingLinks []domain.ReleaseMediaLink
	var existingActors []string
	_ = json.Unmarshal([]byte(galleryJSON), &existingGallery)
	_ = json.Unmarshal([]byte(linksJSON), &existingLinks)
	_ = json.Unmarshal([]byte(actorsJSON), &existingActors)
	gallery = mergeReleaseGallery(existingGallery, gallery)
	links = mergeReleaseMediaLinks(existingLinks, links)
	actors = mergeReleaseActors(existingActors, actors)
	galleryRaw, _ := json.Marshal(gallery)
	linksRaw, _ := json.Marshal(links)
	actorsRaw, _ := json.Marshal(actors)
	if strings.TrimSpace(checkedAt) == "" {
		checkedAt = stamp()
	}
	if _, err = tx.Exec(`UPDATE release_items SET gallery_json=?,media_links_json=?,actors_json=?,media_checked_at=?,updated_at=? WHERE id=?`, string(galleryRaw), string(linksRaw), string(actorsRaw), checkedAt, stamp(), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateReleaseItemGallery(id string, gallery []domain.ReleasePreviewImage, videos []domain.ReleaseMediaLink, refreshedVideoProviders []string, checkedAt string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var galleryJSON, mediaLinksJSON string
	if err = tx.QueryRow(`SELECT gallery_json,media_links_json FROM release_items WHERE id=?`, id).Scan(&galleryJSON, &mediaLinksJSON); errors.Is(err, sql.ErrNoRows) {
		return ErrReleaseWatchNotFound
	} else if err != nil {
		return err
	}
	var existing []domain.ReleasePreviewImage
	var existingLinks []domain.ReleaseMediaLink
	_ = json.Unmarshal([]byte(galleryJSON), &existing)
	_ = json.Unmarshal([]byte(mediaLinksJSON), &existingLinks)
	refreshed := make(map[string]struct{}, len(refreshedVideoProviders))
	for _, provider := range refreshedVideoProviders {
		refreshed[strings.ToLower(strings.TrimSpace(provider))] = struct{}{}
	}
	retainedLinks := make([]domain.ReleaseMediaLink, 0, len(existingLinks))
	for _, link := range existingLinks {
		_, refreshedProvider := refreshed[strings.ToLower(strings.TrimSpace(link.Provider))]
		if link.Kind == "preview_video" && refreshedProvider {
			continue
		}
		retainedLinks = append(retainedLinks, link)
	}
	galleryRaw, err := json.Marshal(mergeReleaseGallery(gallery, existing))
	if err != nil {
		return err
	}
	linksRaw, err := json.Marshal(mergeReleaseMediaLinks(retainedLinks, videos))
	if err != nil {
		return err
	}
	if strings.TrimSpace(checkedAt) == "" {
		_, err = tx.Exec(`UPDATE release_items SET gallery_json=?,media_links_json=?,updated_at=? WHERE id=?`, string(galleryRaw), string(linksRaw), stamp(), id)
	} else {
		_, err = tx.Exec(`UPDATE release_items SET gallery_json=?,media_links_json=?,gallery_checked_at=?,updated_at=? WHERE id=?`, string(galleryRaw), string(linksRaw), checkedAt, stamp(), id)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ResetReleaseItemsMediaChecksForProvider marks items linked to a source as
// needing fresh metadata and gallery lookups. It preserves the item itself,
// its status, lists, images, and source associations.
func (s *Store) ResetReleaseItemsMediaChecksForProvider(provider string) (int, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return 0, errors.New("release source provider is required")
	}
	rows, err := s.db.Query(`SELECT id,sources_json FROM release_items`)
	if err != nil {
		return 0, err
	}
	type candidate struct {
		id string
	}
	var candidates []candidate
	for rows.Next() {
		var id, sourcesJSON string
		if err = rows.Scan(&id, &sourcesJSON); err != nil {
			rows.Close()
			return 0, err
		}
		var sources []domain.ReleaseSourceLink
		if err = json.Unmarshal([]byte(sourcesJSON), &sources); err != nil {
			rows.Close()
			return 0, err
		}
		for _, source := range sources {
			if strings.EqualFold(strings.TrimSpace(source.Provider), provider) {
				candidates = append(candidates, candidate{id: id})
				break
			}
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err = rows.Close(); err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	updatedAt := stamp()
	for _, item := range candidates {
		if _, err = tx.Exec(`UPDATE release_items SET media_checked_at='',gallery_checked_at='',updated_at=? WHERE id=?`, updatedAt, item.id); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return len(candidates), nil
}

func (s *Store) UpdateReleaseItemActors(id string, actors []string) error {
	if len(actors) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var actorsJSON string
	if err = tx.QueryRow(`SELECT actors_json FROM release_items WHERE id=?`, id).Scan(&actorsJSON); errors.Is(err, sql.ErrNoRows) {
		return ErrReleaseWatchNotFound
	} else if err != nil {
		return err
	}
	var existing []string
	_ = json.Unmarshal([]byte(actorsJSON), &existing)
	merged, err := json.Marshal(mergeReleaseActors(existing, actors))
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE release_items SET actors_json=?,updated_at=? WHERE id=?`, string(merged), stamp(), id); err != nil {
		return err
	}
	return tx.Commit()
}

func mergeReleaseGallery(existing, incoming []domain.ReleasePreviewImage) []domain.ReleasePreviewImage {
	merged := make([]domain.ReleasePreviewImage, 0, len(existing)+len(incoming))
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	for _, image := range append(append([]domain.ReleasePreviewImage(nil), incoming...), existing...) {
		raw := strings.TrimSpace(image.URL)
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			continue
		}
		// Image hosts commonly rotate signed query parameters. Treat the same
		// host and path as one image so a refreshed URL replaces an expired one.
		u.RawQuery = ""
		key := strings.ToLower(u.Scheme + "://" + u.Host + u.EscapedPath())
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		image.URL = raw
		image.Provider = cleanReleaseProvider(image.Provider)
		merged = append(merged, image)
		if len(merged) == 20 {
			break
		}
	}
	return merged
}

func mergeReleaseMediaLinks(existing, incoming []domain.ReleaseMediaLink) []domain.ReleaseMediaLink {
	merged := make([]domain.ReleaseMediaLink, 0, len(existing)+len(incoming))
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	for _, link := range append(append([]domain.ReleaseMediaLink(nil), incoming...), existing...) {
		raw := strings.TrimSpace(link.URL)
		link.ResolveURL = strings.TrimSpace(link.ResolveURL)
		link.ResolveProvider = strings.ToLower(strings.TrimSpace(link.ResolveProvider))
		if link.ResolveProvider != "" && (link.Kind != "preview_video" || !isDynamicPreviewProvider(link.ResolveProvider) || !strings.EqualFold(link.Provider, link.ResolveProvider) || link.ResolveURL != "") {
			continue
		}
		if link.ResolveURL != "" {
			resolverURL, ok := normalizeReleaseMediaResolver(link.Provider, link.ResolveURL)
			if !ok {
				continue
			}
			link.ResolveURL = resolverURL
		}
		if raw == "" {
			if link.ResolveProvider == "" {
				continue
			}
		} else {
			u, err := url.Parse(raw)
			if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
				continue
			}
		}
		if link.Kind != "preview_video" && link.Kind != "download" {
			continue
		}
		key := strings.ToLower(link.Kind + "\x00" + raw)
		if link.Kind == "preview_video" {
			key = strings.ToLower(link.Kind + "\x00" + strings.TrimSpace(link.Provider))
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		link.URL = raw
		link.Label = cleanReleaseText(link.Label, 80)
		link.Provider = cleanReleaseProvider(link.Provider)
		merged = append(merged, link)
		if len(merged) == 12 {
			break
		}
	}
	return merged
}

func normalizeReleaseMediaResolver(provider, raw string) (string, bool) {
	if !strings.EqualFold(strings.TrimSpace(provider), "javdb") || len(raw) > 4096 {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || !strings.EqualFold(u.Scheme, "https") ||
		(!strings.EqualFold(u.Host, "javdb.com") && !strings.EqualFold(u.Host, "javdb.com:443")) ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.Opaque != "" {
		return "", false
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) != 4 || parts[0] != "" || parts[1] != "v" || parts[3] != "preview_url" || u.EscapedPath() != u.Path || len(parts[2]) < 1 || len(parts[2]) > 64 {
		return "", false
	}
	for _, r := range parts[2] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return "", false
		}
	}
	return "https://javdb.com" + u.Path, true
}

func isDynamicPreviewProvider(provider string) bool {
	return provider == "r18dev" || provider == "metatube" || provider == "dmm"
}

func cleanReleaseProvider(value string) string { return cleanReleaseText(value, 80) }

func cleanReleaseText(value string, maxLength int) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	runes := []rune(value)
	if len(runes) > maxLength {
		value = string(runes[:maxLength])
	}
	return value
}

func containsString(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func (s *Store) ListReleaseItems(status, listID string, limit int) ([]domain.ReleaseItem, error) {
	if limit < 1 || limit > 500 {
		limit = 100
	}
	query := `SELECT i.id FROM release_items i`
	args := []any{}
	if listID != "" {
		query += ` JOIN release_list_items li ON li.item_id=i.id WHERE li.list_id=?`
		args = append(args, listID)
	} else {
		conditions := make([]string, 0, 2)
		if status != "" {
			conditions = append(conditions, `i.status=?`)
			args = append(args, status)
		}
		if status == "new" {
			conditions = append(conditions, `NOT EXISTS (SELECT 1 FROM release_list_items li WHERE li.item_id=i.id)`)
		}
		if len(conditions) > 0 {
			query += ` WHERE ` + strings.Join(conditions, ` AND `)
		}
	}
	query += ` ORDER BY i.first_seen_at DESC,i.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	items := make([]domain.ReleaseItem, 0, len(ids))
	for _, id := range ids {
		item, getErr := s.GetReleaseItem(id)
		if getErr != nil {
			return nil, getErr
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *Store) GetReleaseItem(id string) (domain.ReleaseItem, error) {
	var item domain.ReleaseItem
	var actorsJSON, galleryJSON, mediaLinksJSON, sources, subscriptions string
	err := s.db.QueryRow(`SELECT id,number,title,release_date,cover_url,actors_json,gallery_json,gallery_checked_at,media_links_json,media_checked_at,status,sources_json,subscription_ids_json,first_seen_at,last_seen_at,updated_at FROM release_items WHERE id=?`, id).
		Scan(&item.ID, &item.Number, &item.Title, &item.ReleaseDate, &item.CoverURL, &actorsJSON, &galleryJSON, &item.GalleryCheckedAt, &mediaLinksJSON, &item.MediaCheckedAt, &item.Status, &sources, &subscriptions, &item.FirstSeenAt, &item.LastSeenAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return item, ErrReleaseWatchNotFound
	}
	if err != nil {
		return item, err
	}
	if err = json.Unmarshal([]byte(sources), &item.Sources); err != nil {
		return item, err
	}
	if err = json.Unmarshal([]byte(actorsJSON), &item.Actors); err != nil {
		return item, err
	}
	if err = json.Unmarshal([]byte(galleryJSON), &item.Gallery); err != nil {
		return item, err
	}
	if err = json.Unmarshal([]byte(mediaLinksJSON), &item.MediaLinks); err != nil {
		return item, err
	}
	if err = json.Unmarshal([]byte(subscriptions), &item.SubscriptionIDs); err != nil {
		return item, err
	}
	if item.Sources == nil {
		item.Sources = []domain.ReleaseSourceLink{}
	}
	if item.Actors == nil {
		item.Actors = []string{}
	}
	if item.Gallery == nil {
		item.Gallery = []domain.ReleasePreviewImage{}
	}
	if item.MediaLinks == nil {
		item.MediaLinks = []domain.ReleaseMediaLink{}
	}
	if item.SubscriptionIDs == nil {
		item.SubscriptionIDs = []string{}
	}
	item.Lists, err = s.ReleaseListsForItem(id)
	return item, err
}

func (s *Store) SetReleaseItemStatus(id, status string) error {
	if status != "new" && status != "seen" && status != "ignored" {
		return fmt.Errorf("%w: invalid release item status", ErrInvalidWorkflow)
	}
	result, err := s.db.Exec(`UPDATE release_items SET status=?,updated_at=? WHERE id=?`, status, stamp(), id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrReleaseWatchNotFound
	}
	return err
}

func (s *Store) ListReleaseLists() ([]domain.ReleaseList, error) {
	rows, err := s.db.Query(`SELECT l.id,l.name,COUNT(li.item_id),l.created_at,l.updated_at FROM release_lists l LEFT JOIN release_list_items li ON li.list_id=l.id GROUP BY l.id ORDER BY l.name COLLATE NOCASE,l.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ReleaseList, 0)
	for rows.Next() {
		var item domain.ReleaseList
		if err = rows.Scan(&item.ID, &item.Name, &item.ItemCount, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) ReleaseListExists(id string) (bool, error) {
	var exists bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM release_lists WHERE id=?)`, strings.TrimSpace(id)).Scan(&exists)
	return exists, err
}

func (s *Store) SaveReleaseList(id, name string) (domain.ReleaseList, error) {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return domain.ReleaseList{}, fmt.Errorf("%w: invalid release list name", ErrInvalidWorkflow)
	}
	now := stamp()
	if id == "" {
		var err error
		id, err = newWorkflowID("list-")
		if err != nil {
			return domain.ReleaseList{}, err
		}
		_, err = s.db.Exec(`INSERT INTO release_lists(id,name,created_at,updated_at) VALUES(?,?,?,?)`, id, name, now, now)
		if err != nil {
			return domain.ReleaseList{}, err
		}
	} else {
		result, err := s.db.Exec(`UPDATE release_lists SET name=?,updated_at=? WHERE id=?`, name, now, id)
		if err != nil {
			return domain.ReleaseList{}, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return domain.ReleaseList{}, err
		}
		if n == 0 {
			return domain.ReleaseList{}, ErrReleaseWatchNotFound
		}
	}
	var item domain.ReleaseList
	err := s.db.QueryRow(`SELECT l.id,l.name,COUNT(li.item_id),l.created_at,l.updated_at FROM release_lists l LEFT JOIN release_list_items li ON li.list_id=l.id WHERE l.id=? GROUP BY l.id`, id).Scan(&item.ID, &item.Name, &item.ItemCount, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func (s *Store) DeleteReleaseList(id string) error {
	if id == "watch-later" {
		return fmt.Errorf("%w: the default list cannot be removed", ErrConflict)
	}
	result, err := s.db.Exec(`DELETE FROM release_lists WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrReleaseWatchNotFound
	}
	return err
}

func (s *Store) AddReleaseItemToList(listID, itemID string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO release_list_items(list_id,item_id,added_at) SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM release_lists WHERE id=?) AND EXISTS(SELECT 1 FROM release_items WHERE id=?)`, listID, itemID, stamp(), listID, itemID)
	if err != nil {
		return err
	}
	var exists int
	if err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM release_lists WHERE id=?) AND EXISTS(SELECT 1 FROM release_items WHERE id=?)`, listID, itemID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrReleaseWatchNotFound
	}
	return nil
}

func (s *Store) RemoveReleaseItemFromList(listID, itemID string) error {
	_, err := s.db.Exec(`DELETE FROM release_list_items WHERE list_id=? AND item_id=?`, listID, itemID)
	return err
}

func (s *Store) ReleaseListsForItem(itemID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT list_id FROM release_list_items WHERE item_id=? ORDER BY list_id`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) BatchSetReleaseItemStatus(ids []string, status string) (int, error) {
	if status != "new" && status != "seen" && status != "ignored" {
		return 0, fmt.Errorf("%w: invalid release item status", ErrInvalidWorkflow)
	}
	ids, err := normalizeReleaseItemIDs(ids)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err = ensureReleaseItemsExist(tx, ids); err != nil {
		return 0, err
	}
	args := []any{status, stamp()}
	args = append(args, releaseItemIDArgs(ids)...)
	result, err := tx.Exec(`UPDATE release_items SET status=?,updated_at=? WHERE id IN (`+releaseItemPlaceholders(len(ids))+`)`, args...)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return int(affected), nil
}

func (s *Store) BatchAddReleaseItemsToList(listID string, ids []string) (int, error) {
	listID = strings.TrimSpace(listID)
	ids, err := normalizeReleaseItemIDs(ids)
	if err != nil {
		return 0, err
	}
	if listID == "" || len(listID) > 128 || strings.ContainsAny(listID, "\x00\r\n") {
		return 0, fmt.Errorf("%w: invalid release list", ErrInvalidWorkflow)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM release_lists WHERE id=?)`, listID).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 0, ErrReleaseWatchNotFound
	}
	if err = ensureReleaseItemsExist(tx, ids); err != nil {
		return 0, err
	}
	args := []any{listID, stamp()}
	args = append(args, releaseItemIDArgs(ids)...)
	result, err := tx.Exec(`INSERT OR IGNORE INTO release_list_items(list_id,item_id,added_at)
		SELECT ?,id,? FROM release_items WHERE id IN (`+releaseItemPlaceholders(len(ids))+`)`, args...)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(`UPDATE release_lists SET updated_at=? WHERE id=?`, stamp(), listID); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return int(affected), nil
}

func (s *Store) BatchRemoveReleaseItemsFromList(listID string, ids []string) (int, error) {
	listID = strings.TrimSpace(listID)
	ids, err := normalizeReleaseItemIDs(ids)
	if err != nil {
		return 0, err
	}
	if listID == "" || len(listID) > 128 || strings.ContainsAny(listID, "\x00\r\n") {
		return 0, fmt.Errorf("%w: invalid release list", ErrInvalidWorkflow)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM release_lists WHERE id=?)`, listID).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 0, ErrReleaseWatchNotFound
	}
	if err = ensureReleaseItemsExist(tx, ids); err != nil {
		return 0, err
	}
	args := []any{listID}
	args = append(args, releaseItemIDArgs(ids)...)
	result, err := tx.Exec(`DELETE FROM release_list_items WHERE list_id=? AND item_id IN (`+releaseItemPlaceholders(len(ids))+`)`, args...)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(`UPDATE release_lists SET updated_at=? WHERE id=?`, stamp(), listID); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return int(affected), nil
}

func (s *Store) DeleteReleaseItems(ids []string) (int, error) {
	ids, err := normalizeReleaseItemIDs(ids)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err = ensureReleaseItemsExist(tx, ids); err != nil {
		return 0, err
	}
	args := releaseItemIDArgs(ids)
	listArgs := []any{stamp()}
	listArgs = append(listArgs, args...)
	if _, err = tx.Exec(`UPDATE release_lists SET updated_at=? WHERE id IN (
		SELECT DISTINCT list_id FROM release_list_items WHERE item_id IN (`+releaseItemPlaceholders(len(ids))+`)
	)`, listArgs...); err != nil {
		return 0, err
	}
	if _, err = tx.Exec(`DELETE FROM release_list_items WHERE item_id IN (`+releaseItemPlaceholders(len(ids))+`)`, args...); err != nil {
		return 0, err
	}
	result, err := tx.Exec(`DELETE FROM release_items WHERE id IN (`+releaseItemPlaceholders(len(ids))+`)`, args...)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return int(affected), nil
}

func normalizeReleaseItemIDs(input []string) ([]string, error) {
	if len(input) == 0 || len(input) > 200 {
		return nil, fmt.Errorf("%w: select between 1 and 200 release items", ErrInvalidWorkflow)
	}
	ids := make([]string, 0, len(input))
	seen := make(map[string]struct{}, len(input))
	for _, id := range input {
		if strings.TrimSpace(id) != id || id == "" || len(id) > 128 || strings.ContainsAny(id, "\x00\r\n") {
			return nil, fmt.Errorf("%w: invalid release item ID", ErrInvalidWorkflow)
		}
		if _, exists := seen[id]; exists {
			return nil, fmt.Errorf("%w: duplicate release item ID", ErrInvalidWorkflow)
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

func ensureReleaseItemsExist(tx *sql.Tx, ids []string) error {
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM release_items WHERE id IN (`+releaseItemPlaceholders(len(ids))+`)`, releaseItemIDArgs(ids)...).Scan(&count); err != nil {
		return err
	}
	if count != len(ids) {
		return ErrReleaseWatchNotFound
	}
	return nil
}

func releaseItemPlaceholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func releaseItemIDArgs(ids []string) []any {
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = id
	}
	return args
}
