package releasewatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"avda/internal/domain"
	"avda/internal/integrations/javdb"
	"avda/internal/metadata"
	"avda/internal/store"
)

type Poller struct {
	store              *store.Store
	fetcher            *Fetcher
	javdb              *javdb.SessionManager
	metadataAdapters   map[string]metadata.Adapter
	workflowDispatcher interface {
		TriggerReleaseWorkflow(context.Context, string, domain.ReleaseItem) error
	}
	queue chan string

	mu                   sync.Mutex
	queued               map[string]bool
	active               map[string]bool
	runContext           context.Context
	mediaBackfillRunning bool
	mediaBackfillPending bool
}

var javBusNumberPattern = regexp.MustCompile(`(?i)^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func (p *Poller) SetWorkflowDispatcher(dispatcher interface {
	TriggerReleaseWorkflow(context.Context, string, domain.ReleaseItem) error
}) {
	if p == nil {
		return
	}
	p.workflowDispatcher = dispatcher
}

func (p *Poller) SetMetadataAdapters(adapters map[string]metadata.Adapter) {
	if p == nil {
		return
	}
	copy := make(map[string]metadata.Adapter, len(adapters))
	for id, adapter := range adapters {
		if adapter != nil {
			copy[id] = adapter
		}
	}
	p.mu.Lock()
	p.metadataAdapters = copy
	p.mu.Unlock()
}

func NewPoller(st *store.Store, javdbManager *javdb.SessionManager) *Poller {
	fetcher := NewFetcher()
	fetcher.JavDB = javdbManager
	return &Poller{store: st, fetcher: fetcher, javdb: javdbManager, queue: make(chan string, 128), queued: map[string]bool{}, active: map[string]bool{}}
}

func (p *Poller) TriggerScan(id string) error {
	if p == nil || p.store == nil {
		return errors.New("追更服务不可用")
	}
	if _, err := p.store.GetReleaseSubscription(id); err != nil {
		return err
	}
	p.mu.Lock()
	if p.queued[id] || p.active[id] {
		p.mu.Unlock()
		return nil
	}
	select {
	case p.queue <- id:
		p.queued[id] = true
		p.mu.Unlock()
		return nil
	default:
		p.mu.Unlock()
		return errors.New("追更扫描队列已满，请稍后再试")
	}
}

func (p *Poller) Run(ctx context.Context) error {
	if p == nil || p.store == nil {
		return errors.New("追更服务不可用")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	p.runContext = ctx
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.runContext = nil
		p.mu.Unlock()
	}()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	// Older discoveries were stored before actor enrichment was added. Backfill
	// their JavDB actor data once at startup so they do not remain incomplete
	// until the next source scan happens to return them again.
	go func() {
		p.backfillReleaseItemActors(ctx)
		if ctx.Err() == nil {
			p.startReleaseMediaBackfill(ctx)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case id := <-p.queue:
			p.mu.Lock()
			delete(p.queued, id)
			if p.active[id] {
				p.mu.Unlock()
				continue
			}
			p.active[id] = true
			p.mu.Unlock()
			p.scan(ctx, id)
			p.mu.Lock()
			delete(p.active, id)
			p.mu.Unlock()
		case <-ticker.C:
			due, err := p.store.DueReleaseSubscriptions(time.Now().UTC(), 20)
			if err != nil {
				continue
			}
			for _, subscription := range due {
				_ = p.TriggerScan(subscription.ID)
			}
		}
	}
}

// TriggerReleaseMediaRefresh resets media lookup timestamps for items linked
// to JavDB and queues a fresh metadata/gallery pass. It is called after the
// JavDB session becomes authenticated so failed startup lookups can be retried.
func (p *Poller) TriggerReleaseMediaRefresh() error {
	if p == nil || p.store == nil {
		return errors.New("追更服务不可用")
	}
	count, err := p.store.ResetReleaseItemsMediaChecksForProvider("javdb")
	if err != nil {
		return err
	}
	p.mu.Lock()
	ctx := p.runContext
	if ctx == nil || ctx.Err() != nil {
		p.mu.Unlock()
		return errors.New("追更服务尚未启动，无法排队重抓")
	}
	p.mu.Unlock()
	if count > 0 {
		p.startReleaseMediaBackfill(ctx)
	}
	return nil
}

func (p *Poller) startReleaseMediaBackfill(ctx context.Context) {
	p.mu.Lock()
	if p.mediaBackfillRunning {
		p.mediaBackfillPending = true
		p.mu.Unlock()
		return
	}
	p.mediaBackfillRunning = true
	p.mu.Unlock()
	go func() {
		for {
			p.backfillReleaseItemMedia(ctx)
			p.mu.Lock()
			if p.mediaBackfillPending && ctx.Err() == nil {
				p.mediaBackfillPending = false
				p.mu.Unlock()
				continue
			}
			p.mediaBackfillRunning = false
			p.mediaBackfillPending = false
			p.mu.Unlock()
			return
		}
	}()
}

func (p *Poller) backfillReleaseItemActors(ctx context.Context) {
	if p == nil || p.store == nil || p.fetcher == nil {
		return
	}
	items, err := p.store.ListReleaseItems("", "", 100)
	if err != nil {
		return
	}
	const maxBackfillItems = 100
	const maxConcurrentLookups = 3
	slots := make(chan struct{}, maxConcurrentLookups)
	var wait sync.WaitGroup
	started := 0
	for _, item := range items {
		if len(item.Actors) > 0 || !hasJavDBDetailSource(item) {
			continue
		}
		if started >= maxBackfillItems {
			break
		}
		select {
		case <-ctx.Done():
			wait.Wait()
			return
		case slots <- struct{}{}:
		}
		started++
		wait.Add(1)
		go func(candidate domain.ReleaseItem) {
			defer wait.Done()
			defer func() { <-slots }()
			lookupCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			_, _ = p.enrichReleaseItemActors(lookupCtx, candidate, 0)
		}(item)
	}
	wait.Wait()
}

func (p *Poller) backfillReleaseItemMedia(ctx context.Context) {
	if p == nil || p.store == nil {
		return
	}
	items, err := p.store.ListReleaseItems("", "", 500)
	if err != nil {
		return
	}
	// JavDB rate-limits repeated detail-page reads. Keep the background pass
	// serial; SessionManager also spaces individual JavDB requests.
	const maxConcurrentLookups = 1
	slots := make(chan struct{}, maxConcurrentLookups)
	var wait sync.WaitGroup
	for _, item := range items {
		if !releaseEnrichmentDue(item) {
			continue
		}
		select {
		case <-ctx.Done():
			wait.Wait()
			return
		case slots <- struct{}{}:
		}
		wait.Add(1)
		go func(candidate domain.ReleaseItem) {
			defer wait.Done()
			defer func() { <-slots }()
			lookupCtx, cancel := context.WithTimeout(ctx, releaseEnrichmentTimeout)
			defer cancel()
			_, _ = p.enrichReleaseItem(lookupCtx, candidate, 0)
		}(item)
	}
	wait.Wait()
}

func releaseMediaEnrichmentDue(item domain.ReleaseItem) bool {
	if strings.TrimSpace(item.Number) == "" {
		return false
	}
	checkedAt, err := time.Parse(time.RFC3339Nano, item.MediaCheckedAt)
	return err != nil || time.Since(checkedAt) >= 24*time.Hour
}

func releaseGalleryEnrichmentDue(item domain.ReleaseItem) bool {
	if strings.TrimSpace(item.Number) == "" {
		return false
	}
	checkedAt, err := time.Parse(time.RFC3339Nano, item.GalleryCheckedAt)
	return err != nil || time.Since(checkedAt) >= 6*time.Hour
}

func releaseEnrichmentDue(item domain.ReleaseItem) bool {
	return releaseMediaEnrichmentDue(item) || releaseGalleryEnrichmentDue(item)
}

// releaseEnrichmentTimeout covers metadata lookup, an optional JavDB detail
// search, and gallery fetches. The previous 8s budget expired before a 10s
// gallery request could finish, so items stayed unchecked.
const releaseEnrichmentTimeout = 45 * time.Second

func hasJavDBDetailSource(item domain.ReleaseItem) bool {
	for _, source := range item.Sources {
		if strings.EqualFold(strings.TrimSpace(source.Provider), "javdb") && strings.TrimSpace(source.DetailURL) != "" {
			return true
		}
	}
	return false
}

func (p *Poller) scan(parent context.Context, id string) {
	subscription, err := p.store.GetReleaseSubscription(id)
	if err != nil {
		return
	}
	if len(subscription.Sources) == 0 {
		_ = p.store.FinishReleaseSubscriptionScan(id, "没有配置可用来源", false, false)
		return
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	settings, settingsErr := p.store.Settings()
	if settingsErr != nil {
		_ = p.store.FinishReleaseSubscriptionScan(id, "读取追更黑名单失败", false, false)
		return
	}
	var failures []string
	anySucceeded := false
	enabledSources, successfulSources := 0, 0
	mediaQueued := map[string]bool{}
	actorQueued := map[string]bool{}
	mediaSlots := make(chan struct{}, 4)
	actorSlots := make(chan struct{}, 4)
	var mediaWait sync.WaitGroup
	var actorWait sync.WaitGroup
	scheduleMedia := func(item domain.ReleaseItem) {
		if !releaseEnrichmentDue(item) || mediaQueued[item.ID] {
			return
		}
		mediaQueued[item.ID] = true
		mediaWait.Add(1)
		go func(candidate domain.ReleaseItem) {
			defer mediaWait.Done()
			select {
			case mediaSlots <- struct{}{}:
				defer func() { <-mediaSlots }()
			case <-ctx.Done():
				return
			}
			_, _ = p.enrichReleaseItem(ctx, candidate, 0)
		}(item)
	}
	scheduleActors := func(item domain.ReleaseItem) {
		if len(item.Actors) > 0 || !hasJavDBDetailSource(item) || actorQueued[item.ID] {
			return
		}
		actorQueued[item.ID] = true
		actorWait.Add(1)
		go func(candidate domain.ReleaseItem) {
			defer actorWait.Done()
			select {
			case actorSlots <- struct{}{}:
				defer func() { <-actorSlots }()
			case <-ctx.Done():
				return
			}
			_, _ = p.enrichReleaseItemActors(ctx, candidate, 0)
		}(item)
	}
	for _, source := range subscription.Sources {
		if !source.Enabled {
			continue
		}
		enabledSources++
		fetchCtx, fetchCancel := context.WithTimeout(ctx, 25*time.Second)
		items, fetchErr := p.fetcher.Fetch(fetchCtx, source, subscription)
		fetchCancel()
		if fetchErr != nil {
			failures = append(failures, source.Provider+"："+safeSourceError(fetchErr))
			continue
		}
		anySucceeded = true
		successfulSources++
		for _, candidate := range items {
			if candidate.Number == "" && candidate.IdentityKey == "" {
				continue
			}
			if skipBeforeSubscriptionStart(subscription, candidate.ReleaseDate) {
				continue
			}
			link := domain.ReleaseSourceLink{SourceID: source.ID, Kind: source.Kind, Provider: source.Provider, Title: subscription.Name, DetailURL: candidate.DetailURL, FeedURL: source.FeedURL}
			initialStatus := "new"
			if !subscription.BaselineComplete && !subscription.IncludeExisting {
				initialStatus = "seen"
			}
			actors := append([]string(nil), candidate.Actors...)
			if name := actressTargetName(subscription); name != "" {
				actors = append(actors, name)
			}
			if kind, _ := BlacklistMatch(settings.ReleaseWatch, candidate.Number, candidate.Title, actors); kind != "" {
				continue
			}
			item, created, saveErr := p.store.UpsertReleaseItemWithActors(candidate.IdentityKey, candidate.Number, candidate.Title, candidate.ReleaseDate, candidate.CoverURL, actors, subscription.ID, initialStatus, link)
			if saveErr != nil {
				failures = append(failures, "保存发现结果失败")
				continue
			}
			scheduleMedia(item)
			scheduleActors(item)
			if subscription.AVDAListID != "" {
				if listErr := p.store.AddReleaseItemToList(subscription.AVDAListID, item.ID); listErr != nil {
					failures = append(failures, "加入 AVDA 清单失败")
				}
			}
			if item.Status == "new" && subscription.WorkflowID != "" && p.workflowDispatcher != nil {
				if triggerErr := p.workflowDispatcher.TriggerReleaseWorkflow(ctx, subscription.WorkflowID, item); triggerErr != nil {
					failures = append(failures, "触发关联工作流失败")
				}
			}
			if created && item.Status == "new" && subscription.JavDBAddMode == "automatic" && subscription.JavDBListID != "" {
				operation, opErr := CreateJavDBAddOperation(p.store, item.Number, subscription.JavDBListID, item.ID)
				if opErr != nil {
					failures = append(failures, "保存 JavDB 收藏操作失败")
				} else {
					p.ExecuteAddOperation(ctx, operation.ID, operation.Input)
				}
			}
		}
	}
	if !anySucceeded && len(failures) == 0 {
		failures = append(failures, "没有启用的来源")
	}
	mediaWait.Wait()
	actorWait.Wait()
	_ = p.store.FinishReleaseSubscriptionScan(id, strings.Join(failures, "；"), anySucceeded, enabledSources > 0 && successfulSources == enabledSources)
}

func (p *Poller) enrichReleaseItem(parent context.Context, item domain.ReleaseItem, lookups int) (domain.ReleaseItem, int) {
	if strings.TrimSpace(item.Number) == "" {
		return item, lookups
	}
	metadataDue := releaseMediaEnrichmentDue(item)
	galleryDue := releaseGalleryEnrichmentDue(item)
	if !metadataDue && !galleryDue {
		return item, lookups
	}
	if metadataDue {
		settings, settingsErr := p.store.Settings()
		if settingsErr == nil {
			p.mu.Lock()
			registry := make(map[string]metadata.Adapter, len(p.metadataAdapters))
			for id, adapter := range p.metadataAdapters {
				registry[id] = adapter
			}
			p.mu.Unlock()
			selection := make([]metadata.AdapterSelection, 0, 4)
			for _, id := range settings.EnabledAdapters {
				if (id != "r18dev" && id != "metatube" && id != "javdb" && id != "dmm") || registry[id] == nil {
					continue
				}
				selection = append(selection, metadata.AdapterSelection{Adapter: id})
				if len(selection) == 4 {
					break
				}
			}
			selection = (metadata.Coordinator{Adapters: registry}).PreferredSelection(selection)
			if len(selection) > 0 {
				lookupCtx, cancel := context.WithTimeout(parent, 20*time.Second)
				result, lookupErr := (metadata.Coordinator{Adapters: registry}).Lookup(lookupCtx, metadata.MetadataQuery{MediaType: "jav", Number: item.Number, Timeout: 20 * time.Second}, metadata.Selection{Adapters: selection})
				cancel()
				if lookupErr == nil {
					gallery := metadataGalleryImages(result)
					linkProvider := result.Provenance["media_links"].Adapter
					links := make([]domain.ReleaseMediaLink, 0, len(result.Metadata.MediaLinks))
					for _, mediaLink := range result.Metadata.MediaLinks {
						link := domain.ReleaseMediaLink{Kind: mediaLink.Kind, Label: mediaLink.Label, Provider: linkProvider}
						if mediaLink.Kind == "preview_video" && isDynamicPreviewProvider(linkProvider) {
							link.ResolveProvider = strings.ToLower(strings.TrimSpace(linkProvider))
						} else {
							link.URL = mediaLink.URL
						}
						links = append(links, link)
					}
					checkedAt := time.Now().UTC().Format(time.RFC3339Nano)
					if err := p.store.UpdateReleaseItemMedia(item.ID, gallery, links, result.Metadata.Actors, checkedAt); err != nil {
						return item, lookups + 1
					}
					lookups++
				}
			}
		}
	}
	if galleryDue {
		gallery := make([]domain.ReleasePreviewImage, 0)
		previewVideos := make([]domain.ReleaseMediaLink, 0)
		seenDetails := map[string]bool{}
		type galleryResult struct {
			assets PreviewAssets
			err    error
		}
		javDBFirst := false
		if status := p.javdb.Status(); status.Configured && status.LastCheck == javdb.StatusAuthenticated {
			javDBFirst = true
		}
		gallerySources := make([]domain.ReleaseSourceLink, 0, len(item.Sources))
		hasJavDBSource, hasJavBusSource := false, false
		for _, source := range item.Sources {
			key := strings.ToLower(strings.TrimSpace(source.Provider)) + "\n" + strings.TrimSpace(source.DetailURL)
			if seenDetails[key] || strings.TrimSpace(source.DetailURL) == "" {
				continue
			}
			seenDetails[key] = true
			gallerySources = append(gallerySources, source)
			switch strings.ToLower(strings.TrimSpace(source.Provider)) {
			case "javdb":
				hasJavDBSource = true
			case "javbus":
				hasJavBusSource = true
			}
		}
		if javDBFirst && !hasJavDBSource {
			lookupCtx, cancel := context.WithTimeout(parent, 15*time.Second)
			if detailURL := p.findJavDBDetailURL(lookupCtx, item.Number); detailURL != "" {
				gallerySources = append(gallerySources, domain.ReleaseSourceLink{Provider: "javdb", DetailURL: detailURL})
			}
			cancel()
		}
		if !hasJavBusSource {
			if detailURL := javBusDetailURL(item.Number); detailURL != "" {
				gallerySources = append(gallerySources, domain.ReleaseSourceLink{Provider: "javbus", DetailURL: detailURL})
			}
		}
		sort.SliceStable(gallerySources, func(i, j int) bool {
			return previewSourcePriority(gallerySources[i].Provider, javDBFirst) < previewSourcePriority(gallerySources[j].Provider, javDBFirst)
		})
		results := make([]galleryResult, len(gallerySources))
		var galleryWait sync.WaitGroup
		gallerySlots := make(chan struct{}, 4)
		for index, source := range gallerySources {
			galleryWait.Add(1)
			go func(index int, candidate domain.ReleaseSourceLink) {
				defer galleryWait.Done()
				select {
				case gallerySlots <- struct{}{}:
					defer func() { <-gallerySlots }()
				case <-parent.Done():
					results[index] = galleryResult{err: parent.Err()}
					return
				}
				lookupCtx, cancel := context.WithTimeout(parent, 20*time.Second)
				assets, err := p.fetcher.PreviewGallery(lookupCtx, candidate)
				cancel()
				results[index] = galleryResult{assets: assets, err: err}
			}(index, source)
		}
		galleryWait.Wait()
		refreshedVideoProviders := make([]string, 0, len(gallerySources))
		anyGallerySourceSucceeded := false
		for index, result := range results {
			lookups++
			if result.err != nil {
				continue
			}
			anyGallerySourceSucceeded = true
			gallery = append(gallery, result.assets.Images...)
			previewVideos = append(previewVideos, result.assets.Videos...)
			provider := strings.ToLower(strings.TrimSpace(gallerySources[index].Provider))
			if provider == "javdb" || provider == "javbus" {
				refreshedVideoProviders = append(refreshedVideoProviders, provider)
			}
		}
		checkedAt := ""
		if anyGallerySourceSucceeded {
			checkedAt = time.Now().UTC().Format(time.RFC3339Nano)
		}
		if err := p.store.UpdateReleaseItemGallery(item.ID, gallery, previewVideos, refreshedVideoProviders, checkedAt); err != nil {
			return item, lookups
		}
	}
	updated, err := p.store.GetReleaseItem(item.ID)
	if err == nil {
		item = updated
	}
	return item, lookups
}

func (p *Poller) findJavDBDetailURL(ctx context.Context, number string) string {
	if p == nil || p.javdb == nil || strings.TrimSpace(number) == "" {
		return ""
	}
	page := p.javdb.Search(ctx, number)
	if page.Status != javdb.StatusAuthenticated {
		return ""
	}
	var exactURL string
	for _, hit := range page.Items {
		if metadata.NormalizeNumber(hit.Number) != metadata.NormalizeNumber(number) {
			continue
		}
		_, canonicalURL, err := javdb.ParseVideoDetailURL(hit.URL)
		if err != nil || exactURL != "" {
			return ""
		}
		exactURL = canonicalURL
	}
	return exactURL
}

var dynamicPreviewProviders = map[string]bool{"dmm": true, "metatube": true, "r18dev": true}

func isDynamicPreviewProvider(provider string) bool {
	return dynamicPreviewProviders[strings.ToLower(strings.TrimSpace(provider))]
}

// ResolveMediaPreviewURL requests a fresh preview URL from the metadata
// provider when the user opens a trailer. Providers such as R18.dev return
// signed CDN URLs that should not be retained in the release database.
func (p *Poller) ResolveMediaPreviewURL(ctx context.Context, provider, number string) (string, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "javbus" {
		if p == nil || p.fetcher == nil {
			return "", errors.New("preview source is unavailable")
		}
		normalizedNumber := metadata.NormalizeNumber(strings.TrimSpace(number))
		detailURL := javBusDetailURL(normalizedNumber)
		if detailURL == "" {
			return "", errors.New("invalid preview number")
		}
		lookupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		assets, err := p.fetcher.PreviewGallery(lookupCtx, domain.ReleaseSourceLink{Provider: "javbus", DetailURL: detailURL})
		if err != nil {
			return "", err
		}
		for _, video := range assets.Videos {
			if video.Kind == "preview_video" && strings.EqualFold(video.Provider, "javbus") {
				return video.URL, nil
			}
		}
		return "", errors.New("JavBus preview URL is unavailable")
	}
	if !isDynamicPreviewProvider(provider) {
		return "", errors.New("unsupported preview provider")
	}
	normalizedNumber := metadata.NormalizeNumber(strings.TrimSpace(number))
	if normalizedNumber == "" || len(normalizedNumber) > 80 {
		return "", errors.New("invalid preview number")
	}
	p.mu.Lock()
	adapter := p.metadataAdapters[provider]
	p.mu.Unlock()
	if adapter == nil {
		return "", errors.New("preview provider is unavailable")
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	candidates, err := adapter.Lookup(lookupCtx, metadata.MetadataQuery{MediaType: "jav", Number: normalizedNumber, Timeout: 10 * time.Second})
	if err != nil {
		return "", err
	}
	for _, candidate := range candidates {
		if metadata.NormalizeNumber(candidate.Metadata.Number) != normalizedNumber || !strings.EqualFold(candidate.Source.Adapter, provider) {
			continue
		}
		for _, link := range candidate.Metadata.MediaLinks {
			if link.Kind != "preview_video" {
				continue
			}
			raw := strings.TrimSpace(link.URL)
			u, parseErr := url.Parse(raw)
			if parseErr != nil || len(raw) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
				continue
			}
			return u.String(), nil
		}
	}
	return "", errors.New("preview URL is unavailable")
}

// OpenMediaPreviewResource streams a preview resource from a supported source.
// The upstream media body is returned to the HTTP layer and is never persisted.
func (p *Poller) OpenMediaPreviewResource(ctx context.Context, provider, rawURL, referer, rangeHeader string) (*http.Response, error) {
	if p == nil || p.fetcher == nil {
		return nil, errors.New("preview source is unavailable")
	}
	return p.fetcher.OpenMediaPreviewResource(ctx, provider, rawURL, referer, rangeHeader)
}

func javBusDetailURL(number string) string {
	number = strings.ToLower(strings.TrimSpace(number))
	if number == "" || len(number) > 64 || !javBusNumberPattern.MatchString(number) {
		return ""
	}
	return "https://www.javbus.com/" + number
}

func previewSourcePriority(provider string, javDBFirst bool) int {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "javdb":
		if javDBFirst {
			return 0
		}
		return 1
	case "javbus":
		if javDBFirst {
			return 1
		}
		return 0
	default:
		return 2
	}
}

func metadataGalleryImages(result metadata.Result) []domain.ReleasePreviewImage {
	images := make([]domain.ReleasePreviewImage, 0)
	for _, outcome := range result.Outcomes {
		if outcome.Error != nil || len(outcome.Candidates) != 1 {
			continue
		}
		for _, candidate := range outcome.Candidates {
			provider := strings.TrimSpace(candidate.Source.Adapter)
			for _, imageURL := range candidate.Metadata.Screenshots {
				images = append(images, domain.ReleasePreviewImage{URL: imageURL, Provider: provider})
			}
		}
	}
	return images
}

func (p *Poller) enrichReleaseItemActors(parent context.Context, item domain.ReleaseItem, lookups int) (domain.ReleaseItem, int) {
	if p == nil || p.fetcher == nil || strings.TrimSpace(item.ID) == "" {
		return item, lookups
	}
	for _, source := range item.Sources {
		if !strings.EqualFold(strings.TrimSpace(source.Provider), "javdb") || strings.TrimSpace(source.DetailURL) == "" {
			continue
		}
		lookupCtx, cancel := context.WithTimeout(parent, 45*time.Second)
		actors := p.fetcher.actorsFromJavDBDetail(lookupCtx, source.DetailURL)
		cancel()
		lookups++
		if len(actors) == 0 {
			return item, lookups
		}
		if err := p.store.UpdateReleaseItemActors(item.ID, actors); err != nil {
			return item, lookups
		}
		if updated, err := p.store.GetReleaseItem(item.ID); err == nil {
			item = updated
		}
		return item, lookups
	}
	return item, lookups
}

func actressTargetName(subscription domain.ReleaseSubscription) string {
	if subscription.TargetType != "actress" {
		return ""
	}
	value := strings.TrimSpace(subscription.TargetValue)
	if value == "" || len(value) > 120 || strings.Contains(value, "://") {
		return ""
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return value
		}
	}
	return ""
}

func beforeSubscriptionStart(start, date string) bool {
	if strings.TrimSpace(start) == "" || strings.TrimSpace(date) == "" {
		return false
	}
	startTime, err := time.Parse(time.RFC3339Nano, start)
	if err != nil {
		startTime, err = time.Parse("2006-01-02", start)
		if err != nil {
			return false
		}
	}
	dateTime, err := time.Parse("2006-01-02", strings.TrimSpace(date))
	if err != nil {
		return false
	}
	return dateTime.Before(startTime)
}

func skipBeforeSubscriptionStart(subscription domain.ReleaseSubscription, releaseDate string) bool {
	return !subscription.IncludeExisting && beforeSubscriptionStart(subscription.StartAfter, releaseDate)
}

func safeSourceError(err error) string {
	if errors.Is(err, javdb.ErrPageRequiresLogin) || errors.Is(err, javdb.ErrPageSessionUnavailable) {
		return "JavDB 登录会话不可用，请在专用浏览器中重新检查登录状态"
	}
	if errors.Is(err, javdb.ErrPageRequiresAgeCheck) {
		return "JavDB 需要完成年龄确认，请在专用浏览器中确认后重试"
	}
	if errors.Is(err, javdb.ErrPageChallenged) {
		return "JavDB 暂时拦截了读取请求，请稍后重试"
	}
	if errors.Is(err, errAgeGate) {
		return "来源站点要求成年确认"
	}
	if errors.Is(err, errBlocked) {
		return "来源站点要求验证或暂时无法访问"
	}
	if errors.Is(err, errFeedFormat) {
		return "来源没有返回可识别的 RSS/Atom 内容"
	}
	message := err.Error()
	if index := strings.Index(message, "HTTP "); index >= 0 {
		status := strings.TrimSpace(message[index+5:])
		if end := strings.IndexFunc(status, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
			status = status[:end]
		}
		if status != "" {
			return "来源返回 HTTP " + status

		}
	}
	return "来源读取失败或暂时不可用"
}

type javDBAddInput struct {
	Number        string `json:"number"`
	ListID        string `json:"list_id"`
	ReleaseItemID string `json:"release_item_id,omitempty"`
}

func CreateJavDBAddOperation(st *store.Store, number, listID, releaseItemID string) (domain.Operation, error) {
	number = metadata.NormalizeNumber(number)
	listID = strings.TrimSpace(listID)
	if number == "" || listID == "" {
		return domain.Operation{}, errors.New("作品编号和 JavDB 清单都必须指定")
	}
	input, err := json.Marshal(javDBAddInput{Number: number, ListID: listID, ReleaseItemID: releaseItemID})
	if err != nil {
		return domain.Operation{}, err
	}
	return st.CreateOperation(store.NewOperation{Kind: "javdb.add_to_list", MediaKey: number, GroupID: releaseItemID, Input: input, MaxAttempts: 1})
}

func ExecuteJavDBAddOperation(ctx context.Context, st *store.Store, manager *javdb.SessionManager, id string, inputJSON []byte) {
	if err := st.StartOperation(id); err != nil {
		return
	}
	var input javDBAddInput
	if json.Unmarshal(inputJSON, &input) != nil || metadata.NormalizeNumber(input.Number) == "" || strings.TrimSpace(input.ListID) == "" {
		_ = st.FinishOperation(id, "failed", "invalid_input", "JavDB 加入清单参数无法读取", nil)
		return
	}
	if manager == nil || !manager.Status().Configured {
		_ = st.FinishOperation(id, "needs_review", "javdb_not_configured", "请先登录 JavDB；没有发送清单修改", nil)
		return
	}
	workCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	page := manager.Search(workCtx, input.Number)
	if page.Status != javdb.StatusAuthenticated {
		result, _ := json.Marshal(map[string]any{"number": input.Number, "list_id": input.ListID, "outcome": "not_attempted", "status": page.Status})
		_ = st.FinishOperation(id, "needs_review", "javdb_search_unavailable", "JavDB 无法完成番号核对，没有发送清单修改", result)
		return
	}
	hits := make([]javdb.SearchHit, 0, 1)
	for _, hit := range page.Items {
		if metadata.NormalizeNumber(hit.Number) == metadata.NormalizeNumber(input.Number) {
			hits = append(hits, hit)
		}
	}
	if len(hits) != 1 {
		code, message := "javdb_exact_match_missing", "JavDB 未返回唯一的精确番号匹配，没有发送清单修改"
		if len(hits) > 1 {
			code, message = "javdb_exact_match_ambiguous", "JavDB 返回多个相同番号的作品，没有发送清单修改"
		}
		result, _ := json.Marshal(map[string]any{"number": input.Number, "list_id": input.ListID, "outcome": "not_attempted", "matches": len(hits)})
		_ = st.FinishOperation(id, "needs_review", code, message, result)
		return
	}
	videoID, err := javdb.ParseVideoID(hits[0].VideoID)
	if err != nil {
		var parsed string
		parsed, _, err = javdb.ParseVideoDetailURL(hits[0].URL)
		videoID = javdb.VideoID(parsed)
	}
	if err != nil {
		_ = st.FinishOperation(id, "needs_review", "javdb_exact_match_invalid", "JavDB 作品引用无效，没有发送清单修改", nil)
		return
	}
	result := manager.AddToList(workCtx, videoID, input.ListID)
	status, code, message := "succeeded", "", ""
	switch result.Outcome {
	case javdb.AddAdded, javdb.AddAlreadyAdded:
	case javdb.AddListNotFound:
		status, code, message = "needs_review", "javdb_list_not_found", "JavDB 没有找到指定清单；请刷新清单后再确认"
	case javdb.AddUncertain:
		status, code, message = "needs_review", "javdb_add_uncertain", "JavDB 加入结果无法确认；请先核对清单状态，不要直接重试"
	default:
		status, code, message = "failed", "javdb_add_not_attempted", "JavDB 未发送加入请求；请检查登录状态后重试"
	}
	resultJSON, _ := json.Marshal(map[string]any{"number": input.Number, "list_id": input.ListID, "video_url": hits[0].URL, "outcome": result.Outcome, "attempted": result.Attempted, "status": result.Status})
	_ = st.FinishOperation(id, status, code, message, resultJSON)
}

func (p *Poller) ExecuteAddOperation(ctx context.Context, id string, input []byte) {
	ExecuteJavDBAddOperation(ctx, p.store, p.javdb, id, input)
}

func (p *Poller) ScanNow(id string) error { return p.TriggerScan(id) }

func (p *Poller) String() string { return fmt.Sprintf("releasewatch poller (%d queued)", len(p.queue)) }
