package mcpserver

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"avda/internal/domain"
	"avda/internal/files"
)

var (
	operationCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	providerLabelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)
	hexDigestPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func operationCode(value string) string {
	if operationCodePattern.MatchString(value) {
		return value
	}
	return ""
}

func operationDisplayText(value string) string {
	if len(value) > 1024 || strings.ContainsAny(value, "/\\?=@") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return ""
	}
	return value
}

func operationErrorMessage(code string) string {
	switch code {
	case "":
		return ""
	case "partial_success":
		return "Some assets were saved or unchanged and some failed. Check the asset outcomes."
	case "stale_plan":
		return "The confirmed plan is stale. AVDA stopped this apply before writing files."
	case "plan_blocked", "blocked_plan":
		return "AVDA found blockers. Review the preview in AVDA before confirming."
	case "library_directory_not_found":
		return "AVDA could not find the library work directory."
	case "rescrape_apply_failed":
		return "The rescrape apply failed. Check any recorded asset outcomes."
	case "cancelled":
		return "The operation was cancelled. Inspect the evidence before drawing conclusions about writes."
	default:
		return "Review the operation in AVDA for further details."
	}
}

type metadataSourceEvidence struct {
	Adapter  string `json:"adapter,omitempty"`
	Upstream string `json:"upstream,omitempty"`
	Manual   bool   `json:"manual,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
}

func (s metadataSourceEvidence) sanitized() metadataSourceEvidence {
	if !providerLabelPattern.MatchString(s.Adapter) {
		s.Adapter = ""
	}
	if !providerLabelPattern.MatchString(s.Upstream) {
		s.Upstream = ""
	}
	return s
}

type metadataOutcomeEvidence struct {
	Adapter        string `json:"adapter"`
	CandidateCount int    `json:"candidate_count"`
	ErrorCode      string `json:"error_code,omitempty"`
	Retryable      bool   `json:"retryable,omitempty"`
}

type metadataDisplayFields struct {
	Number      string   `json:"number,omitempty"`
	Title       string   `json:"title,omitempty"`
	ReleaseDate string   `json:"release_date,omitempty"`
	Maker       string   `json:"maker,omitempty"`
	Actors      []string `json:"actors,omitempty"`
}

type metadataEvidence struct {
	metadataDisplayFields
	NeedsReview bool                                `json:"needs_review"`
	Provenance  map[string]metadataSourceEvidence   `json:"provenance,omitempty"`
	Differences map[string][]metadataSourceEvidence `json:"differences,omitempty"`
	Outcomes    []metadataOutcomeEvidence           `json:"outcomes,omitempty"`
}

func operationMetadata(metadataJSON, lookupJSON json.RawMessage) *metadataEvidence {
	var lookup struct {
		Metadata    json.RawMessage                   `json:"metadata"`
		NeedsReview bool                              `json:"needs_review"`
		Provenance  map[string]metadataSourceEvidence `json:"provenance"`
		Differences map[string][]struct {
			Source metadataSourceEvidence `json:"source"`
		} `json:"differences"`
		Outcomes []struct {
			Adapter    string            `json:"adapter"`
			Candidates []json.RawMessage `json:"candidates"`
			Error      *struct {
				Kind      string `json:"kind"`
				Retryable bool   `json:"retryable"`
			} `json:"error"`
		} `json:"outcomes"`
	}
	_ = json.Unmarshal(lookupJSON, &lookup)
	if len(metadataJSON) == 0 {
		metadataJSON = lookup.Metadata
	}
	var evidence metadataEvidence
	if json.Unmarshal(metadataJSON, &evidence.metadataDisplayFields) != nil && len(lookup.Outcomes) == 0 {
		return nil
	}
	evidence.Number = operationDisplayText(evidence.Number)
	evidence.Title = operationDisplayText(evidence.Title)
	evidence.ReleaseDate = operationDisplayText(evidence.ReleaseDate)
	evidence.Maker = operationDisplayText(evidence.Maker)
	actors := evidence.Actors[:0]
	for _, actor := range evidence.Actors {
		if name := operationDisplayText(actor); name != "" {
			actors = append(actors, name)
		}
	}
	evidence.Actors = actors
	evidence.NeedsReview = lookup.NeedsReview
	if len(lookup.Provenance) > 0 {
		evidence.Provenance = make(map[string]metadataSourceEvidence, len(lookup.Provenance))
		for field, source := range lookup.Provenance {
			if operationCode(field) != "" {
				evidence.Provenance[field] = source.sanitized()
			}
		}
	}
	if len(lookup.Differences) > 0 {
		evidence.Differences = make(map[string][]metadataSourceEvidence, len(lookup.Differences))
		for field, alternatives := range lookup.Differences {
			if operationCode(field) != "" {
				for _, alternative := range alternatives {
					evidence.Differences[field] = append(evidence.Differences[field], alternative.Source.sanitized())
				}
			}
		}
	}
	for _, outcome := range lookup.Outcomes {
		if !providerLabelPattern.MatchString(outcome.Adapter) {
			continue
		}
		item := metadataOutcomeEvidence{Adapter: outcome.Adapter, CandidateCount: len(outcome.Candidates)}
		if outcome.Error != nil {
			item.ErrorCode, item.Retryable = operationCode(outcome.Error.Kind), outcome.Error.Retryable
		}
		evidence.Outcomes = append(evidence.Outcomes, item)
	}
	return &evidence
}

type rescrapeAssetEvidence struct {
	Role         string `json:"role"`
	Status       string `json:"status"`
	KeptExisting bool   `json:"kept_existing,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Size         int64  `json:"size,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
}

func assetEvidence(asset files.RescrapeFileResult) rescrapeAssetEvidence {
	evidence := rescrapeAssetEvidence{Role: asset.Role, Status: asset.Status, KeptExisting: asset.KeptPath != "", Size: asset.Size}
	if hexDigestPattern.MatchString(asset.SHA256) {
		evidence.SHA256 = asset.SHA256
	}
	switch asset.Reason {
	case "skip", "unavailable", "no_source_url", "download_failed", "write_failed", "invalid_target_name",
		"http_status", "request_failed", "invalid_url", "invalid_image", "unsupported_type", "size_limit", "total_size_limit", "placeholder_image":
		evidence.Reason = asset.Reason
	}
	return evidence
}

type rescrapeEvidence struct {
	PreviewOperationID string                  `json:"preview_operation_id,omitempty"`
	PlanVersion        string                  `json:"plan_version,omitempty"`
	Partial            bool                    `json:"partial,omitempty"`
	Assets             []rescrapeAssetEvidence `json:"assets,omitempty"`
	PreservedMedia     *int                    `json:"preserved_media_count,omitempty"`
	Blockers           int                     `json:"blocker_count,omitempty"`
	CompletedAt        *time.Time              `json:"completed_at,omitempty"`
}

type rescrapeNextAction struct {
	Kind        string   `json:"kind"`
	OperationID string   `json:"operation_id"`
	PlanVersion string   `json:"plan_version,omitempty"`
	Roles       []string `json:"roles,omitempty"`
}

type rescrapePreviewResult struct {
	Version        string                  `json:"version"`
	Metadata       json.RawMessage         `json:"metadata"`
	MetadataResult json.RawMessage         `json:"metadata_result"`
	NFODiff        struct{ Status string } `json:"nfo_diff"`
	Images         []struct {
		Role   string `json:"role"`
		Status string `json:"status"`
	} `json:"images"`
	PreservedMedia []json.RawMessage `json:"preserved_media"`
	Blockers       []json.RawMessage `json:"blockers"`
}

func (s *Server) addOperationEvidence(ctx context.Context, op domain.Operation, view map[string]any) {
	var md *metadataEvidence
	switch op.Kind {
	case "metadata.lookup":
		md = operationMetadata(nil, op.Result)
	case "library.rescrape_preview":
		var preview rescrapePreviewResult
		if json.Unmarshal(op.Result, &preview) == nil && hexDigestPattern.MatchString(preview.Version) {
			md = operationMetadata(preview.Metadata, preview.MetadataResult)
			preserved := len(preview.PreservedMedia)
			evidence := rescrapeEvidence{PlanVersion: preview.Version, PreservedMedia: &preserved, Blockers: len(preview.Blockers)}
			evidence.Assets = appendPreviewAsset(evidence.Assets, "nfo", preview.NFODiff.Status)
			for _, image := range preview.Images {
				evidence.Assets = appendPreviewAsset(evidence.Assets, image.Role, image.Status)
			}
			view["rescrape"] = evidence
		}
		view["next_action"] = rescrapeAction(op, preview.Version, nil)
	case "library.rescrape_apply":
		var input struct {
			PreviewOperationID string                   `json:"preview_operation_id"`
			Metadata           json.RawMessage          `json:"metadata"`
			Plan               struct{ Version string } `json:"plan"`
		}
		_ = json.Unmarshal(op.Input, &input)
		var lookup json.RawMessage
		evidence := rescrapeEvidence{}
		if input.PreviewOperationID != "" && input.PreviewOperationID != op.ID && !strings.ContainsAny(input.PreviewOperationID, "/\\\x00") {
			evidence.PreviewOperationID = input.PreviewOperationID
			var linked struct {
				Operation struct {
					Kind   string                `json:"kind"`
					Result rescrapePreviewResult `json:"result"`
				} `json:"operation"`
			}
			if s.api.Get(ctx, "/api/v1/operations/"+url.PathEscape(input.PreviewOperationID), &linked) == nil &&
				linked.Operation.Kind == "library.rescrape_preview" && linked.Operation.Result.Version == input.Plan.Version {
				lookup = linked.Operation.Result.MetadataResult
			}
		}
		md = operationMetadata(input.Metadata, lookup)
		if hexDigestPattern.MatchString(input.Plan.Version) {
			evidence.PlanVersion = input.Plan.Version
		}
		var receipt files.RescrapeReceipt
		var failedRoles []string
		if json.Unmarshal(op.Result, &receipt) == nil && evidence.PlanVersion != "" && receipt.PlanVersion == evidence.PlanVersion {
			preserved := len(receipt.PreservedMedia)
			evidence.PreservedMedia = &preserved
			evidence.Partial = receipt.Partial
			if !receipt.CompletedAt.IsZero() {
				evidence.CompletedAt = &receipt.CompletedAt
			}
			for _, asset := range receipt.Results {
				if rescrapeRole(asset.Role) {
					switch asset.Status {
					case "saved", "unchanged", "skipped", "failed":
						evidence.Assets = append(evidence.Assets, assetEvidence(asset))
					}
				}
			}
			for _, role := range []string{"nfo", "poster", "landscape"} {
				for _, asset := range evidence.Assets {
					if asset.Role == role && asset.Status == "failed" {
						failedRoles = append(failedRoles, role)
						break
					}
				}
			}
		}
		view["rescrape"] = evidence
		view["next_action"] = rescrapeAction(op, evidence.PlanVersion, failedRoles)
	}
	if md != nil {
		view["metadata"] = md
	}
}

func rescrapeRole(role string) bool {
	return role == "nfo" || role == "poster" || role == "landscape"
}

func appendPreviewAsset(assets []rescrapeAssetEvidence, role, status string) []rescrapeAssetEvidence {
	if rescrapeRole(role) {
		switch status {
		case "create", "update", "unchanged", "unavailable", "skip":
			return append(assets, rescrapeAssetEvidence{Role: role, Status: status})
		}
	}
	return assets
}

func rescrapeAction(op domain.Operation, version string, failedRoles []string) rescrapeNextAction {
	action := rescrapeNextAction{Kind: "inspect_in_avda", OperationID: op.ID}
	switch {
	case op.Status == "pending" || op.Status == "running":
		action.Kind = "poll_operation"
	case op.Kind == "library.rescrape_preview" && op.Status == "succeeded" && hexDigestPattern.MatchString(version):
		action.Kind, action.PlanVersion = "review_and_confirm_preview", version
	case op.Kind == "library.rescrape_apply" && op.Status == "succeeded":
		action.Kind = "complete"
	case op.Kind == "library.rescrape_apply" && op.Status == "failed" && op.ErrorCode == "stale_plan" && version != "":
		action.Kind = "create_fresh_preview"
	case op.Kind == "library.rescrape_apply" && len(failedRoles) > 0 &&
		((op.Status == "needs_review" && op.ErrorCode == "partial_success") || (op.Status == "failed" && op.ErrorCode == "rescrape_apply_failed")):
		action.Kind, action.Roles = "preview_failed_roles", failedRoles
	}
	return action
}
