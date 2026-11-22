package domain

type WorkContext struct {
	ID             string `json:"work_id"`
	Identity       string `json:"identity,omitempty"`
	IdentityOrigin string `json:"identity_origin"`
	Title          string `json:"title,omitempty"`
	Source         string `json:"source,omitempty"`
	SourceID       string `json:"source_id,omitempty"`
	RootKey        string `json:"root,omitempty"`
	SourcePath     string `json:"path,omitempty"`
	PathKind       string `json:"path_kind,omitempty"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}
