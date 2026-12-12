package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"avda/internal/domain"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOperationToolShowsRescrapeEvidence(t *testing.T) {
	version := strings.Repeat("a", 64)
	digest := strings.Repeat("b", 64)
	previewResult := json.RawMessage(`{"version":"` + version + `","target_directory":"PrivateRelativePath",` +
		`"nfo_diff":{"status":"update","after_content":"PrivateNFO"},"images":[{"role":"landscape","status":"update","source_url":"https://internal.invalid/?token=PreviewSecret"}],` +
		`"preserved_media":[{"path":"PrivateRelativePath/a.strm"}],"metadata":{"number":"ABC-123","title":"Selected title","maker":"Example Studio","actors":["Example Performer"],"description":"PrivateDescription","cover_url":"https://internal.invalid/?token=PreviewSecret"},` +
		`"metadata_result":{"needs_review":true,"provenance":{"title":{"adapter":"metatube","upstream":"JavBus","url":"https://internal.invalid/?token=ProvenanceSecret"}},` +
		`"differences":{"title":[{"value":"Selected title","source":{"adapter":"metatube","upstream":"JavBus"}},{"value":"Alternative title","source":{"adapter":"dmm","upstream":"FANZA"}}]},` +
		`"outcomes":[{"adapter":"metatube","candidates":[{}]},{"adapter":"dmm","error":{"kind":"rate_limited","retryable":true,"message":"PrivateAdapterError"}}]}}`)
	applyInput := json.RawMessage(`{"preview_operation_id":"preview","plan":{"version":"` + version + `"},"metadata":{"number":"ABC-123","title":"Selected title","poster_url":"https://internal.invalid/?token=ApplySecret"}}`)
	ops := map[string]domain.Operation{
		"preview": {ID: "preview", Kind: "library.rescrape_preview", Status: "succeeded", Result: previewResult, RetryOf: "prior-apply"},
		"partial": {
			ID: "partial", Kind: "library.rescrape_apply", Status: "needs_review", ErrorCode: "partial_success", ErrorMessage: "PrivateRawError", Input: applyInput,
			IdempotencyKey: "PrivateIdempotencyKey",
			Progress:       json.RawMessage(`{"phase":"images","current_file":"/Users/PrivateAbsolutePath/file","bytes_done":36}`),
			Result: json.RawMessage(`{"plan_version":"` + version + `","partial":true,"completed_at":"2026-12-13T12:00:00Z",` +
				`"preserved_media":[{"path":"PrivateRelativePath/a.strm"},{"path":"PrivateRelativePath/b.mp4"}],"results":[` +
				`{"role":"nfo","status":"saved","path":"PrivateRelativePath/ABC-123.nfo","size":42,"sha256":"` + digest + `"},` +
				`{"role":"landscape","status":"failed","kept_path":"PrivateRelativePath/landscape.jpg","reason":"http_status"},` +
				`{"role":"landscape","status":"failed","reason":"PrivateAssetError"}]}`),
		},
		"stale": {ID: "stale", Kind: "library.rescrape_apply", Status: "failed", ErrorCode: "stale_plan", Input: applyInput},
		"lookup": {
			ID: "lookup", Kind: "metadata.lookup", Status: "succeeded", Result: json.RawMessage(`{"metadata":{"number":"ABC-123","title":"Lookup title"},` +
				`"provenance":{"title":{"manual":true,"locked":true}},"outcomes":[{"adapter":"dmm","candidates":[{},{}]}]}`),
		},
	}
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer PrivateAdminToken" {
			t.Errorf("unexpected operation API request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		op, ok := ops[strings.TrimPrefix(r.URL.Path, "/api/v1/operations/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]domain.Operation{"operation": op})
	}))
	defer httpServer.Close()
	api, err := NewAPI(httpServer.URL, "PrivateAdminToken")
	if err != nil {
		t.Fatal(err)
	}
	server, err := New(api)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.MCP().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "evidence-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	for _, tc := range []struct {
		id   string
		want []string
	}{
		{"preview", []string{`"retry_of":"prior-apply"`, `"kind":"review_and_confirm_preview"`, `"plan_version":"` + version + `"`, `"title":"Selected title"`,
			`"role":"landscape","status":"update"`, `"candidate_count":1`, `"error_code":"rate_limited"`, `"retryable":true`, `"differences":{"title"`, `"upstream":"FANZA"`}},
		{"partial", []string{`"preview_operation_id":"preview"`, `"kind":"preview_failed_roles"`, `"roles":["landscape"]`, `"kept_existing":true`, `"reason":"http_status"`,
			`"sha256":"` + digest + `"`, `"preserved_media_count":2`, `"completed_at":"2026-12-13T12:00:00Z"`, `"bytes_done":36`, `"upstream":"JavBus"`}},
		{"stale", []string{`"kind":"create_fresh_preview"`, `"error_code":"stale_plan"`}},
		{"lookup", []string{`"title":"Lookup title"`, `"candidate_count":2`, `"manual":true`, `"locked":true`}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "avda_get_operation", Arguments: map[string]any{"operation_id": tc.id}})
			if err != nil || result.IsError {
				t.Fatalf("tool result = %+v, err = %v", result, err)
			}
			encoded, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(encoded), want) {
					t.Errorf("missing evidence %q in %s", want, encoded)
				}
			}
			for _, series := range []any{result.StructuredContent, result.Content} {
				encoded, err := json.Marshal(series)
				if err != nil {
					t.Fatal(err)
				}
				for _, prohibited := range []string{"Private", "Secret", "internal.invalid", `"target_directory"`, `"source_url"`, `"input"`, `"result"`} {
					if strings.Contains(string(encoded), prohibited) {
						t.Errorf("unexpected field or value %q in %s", prohibited, encoded)
					}
				}
			}
		})
	}
}
