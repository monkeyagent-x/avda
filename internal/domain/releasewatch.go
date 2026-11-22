package domain

type ReleaseSource struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // rsshub or direct
	Provider string `json:"provider"`
	FeedURL  string `json:"feed_url,omitempty"`
	PageURL  string `json:"page_url"`
	Enabled  bool   `json:"enabled"`
}

type ReleaseSubscription struct {
	ID               string          `json:"id"`
	ExternalProvider string          `json:"external_provider,omitempty"`
	ExternalType     string          `json:"external_type,omitempty"`
	ExternalID       string          `json:"external_id,omitempty"`
	WorkflowID       string          `json:"workflow_id,omitempty"`
	Name             string          `json:"name"`
	TargetType       string          `json:"target_type"`
	TargetValue      string          `json:"target_value"`
	Enabled          bool            `json:"enabled"`
	IntervalMinutes  int             `json:"interval_minutes"`
	IncludeExisting  bool            `json:"include_existing"`
	BaselineComplete bool            `json:"baseline_complete"`
	Sources          []ReleaseSource `json:"sources"`
	AVDAListID       string          `json:"avda_list_id,omitempty"`
	JavDBListID      string          `json:"javdb_list_id,omitempty"`
	JavDBAddMode     string          `json:"javdb_add_mode"`
	StartAfter       string          `json:"start_after,omitempty"`
	LastCheckedAt    string          `json:"last_checked_at,omitempty"`
	LastSuccessAt    string          `json:"last_success_at,omitempty"`
	NextScanAt       string          `json:"next_scan_at,omitempty"`
	LastError        string          `json:"last_error,omitempty"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
}

type ReleaseSourceLink struct {
	SourceID  string `json:"source_id"`
	Kind      string `json:"kind"`
	Provider  string `json:"provider"`
	Title     string `json:"title,omitempty"`
	DetailURL string `json:"detail_url"`
	FeedURL   string `json:"feed_url,omitempty"`
	SeenAt    string `json:"seen_at"`
}

type ReleaseItem struct {
	ID               string                `json:"id"`
	Number           string                `json:"number,omitempty"`
	Title            string                `json:"title"`
	ReleaseDate      string                `json:"release_date,omitempty"`
	CoverURL         string                `json:"cover_url,omitempty"`
	Actors           []string              `json:"actors,omitempty"`
	Gallery          []ReleasePreviewImage `json:"gallery,omitempty"`
	MediaLinks       []ReleaseMediaLink    `json:"media_links,omitempty"`
	MediaCheckedAt   string                `json:"media_checked_at,omitempty"`
	GalleryCheckedAt string                `json:"gallery_checked_at,omitempty"`
	Status           string                `json:"status"`
	Sources          []ReleaseSourceLink   `json:"sources"`
	SubscriptionIDs  []string              `json:"subscription_ids"`
	Lists            []string              `json:"list_ids"`
	FirstSeenAt      string                `json:"first_seen_at"`
	LastSeenAt       string                `json:"last_seen_at"`
	UpdatedAt        string                `json:"updated_at"`
}

type ReleasePreviewImage struct {
	URL      string `json:"url"`
	Provider string `json:"provider,omitempty"`
}

type ReleaseMediaLink struct {
	Kind            string `json:"kind"`
	Label           string `json:"label,omitempty"`
	URL             string `json:"url"`
	Provider        string `json:"provider,omitempty"`
	ResolveURL      string `json:"resolve_url,omitempty"`
	ResolveProvider string `json:"resolve_provider,omitempty"`
}

type ReleaseList struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ItemCount int    `json:"item_count"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}
