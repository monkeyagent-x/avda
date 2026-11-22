package aria2

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNormalizeURLLimitsJSONRPCAddress(t *testing.T) {
	for _, input := range []string{
		"https://user:password@example.com/jsonrpc",
		"https://example.com/jsonrpc?token=secret",
		"https://example.com/other",
		"https://example.com/ariabt/other",
		"https://example.com/ariabt/../jsonrpc",
		"https://example.com/aria%2Fbt/jsonrpc",
		"https://example.com//ariabt/jsonrpc",
		"https://example.com/aria\\bt/jsonrpc",
		"file:///tmp/aria2.sock",
		"http://0.0.0.0:6800/jsonrpc",
		"http://224.0.0.1:6800/jsonrpc",
	} {
		if _, err := NormalizeURL(input); err == nil {
			t.Errorf("NormalizeURL(%q) unexpectedly succeeded", input)
		}
	}
	for input, want := range map[string]string{
		"http://localhost:6800":                     "http://localhost:6800/jsonrpc",
		"https://aria2.example/jsonrpc":             "https://aria2.example/jsonrpc",
		"http://seedbox.example.com/ariabt/jsonrpc": "http://seedbox.example.com/ariabt/jsonrpc",
	} {
		got, err := NormalizeURL(input)
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

func TestReadBatchReturnsSanitizedProgressAndUsesToken(t *testing.T) {
	const secret = "test-rpc-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/jsonrpc" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var calls []rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&calls); err != nil {
			t.Errorf("decode batch: %v", err)
			return
		}
		if len(calls) != 4 {
			t.Errorf("batch contains %d calls, want 4", len(calls))
		}
		methods := map[string]bool{}
		for _, call := range calls {
			methods[call.Method] = true
			if len(call.Params) == 0 || call.Params[0] != "token:"+secret {
				t.Errorf("RPC token missing from %s request", call.Method)
			}
		}
		for _, method := range []string{"aria2.getGlobalStat", "aria2.tellActive", "aria2.tellWaiting", "aria2.tellStopped"} {
			if !methods[method] {
				t.Errorf("missing RPC method %s", method)
			}
		}
		_, _ = w.Write([]byte(`[
            {"jsonrpc":"2.0","id":"global","result":{"downloadSpeed":"1024","uploadSpeed":"12","numActive":"1","numWaiting":"2","numStopped":"3"}},
            {"jsonrpc":"2.0","id":"active","result":[{"gid":"abcdef0123456789","status":"active","totalLength":"1000","completedLength":"500","downloadSpeed":"1024","uploadSpeed":"12","files":[{"path":"/private/downloads/title.mkv","length":"1000","completedLength":"500","selected":"true"}]}]},
            {"jsonrpc":"2.0","id":"waiting","result":[]},
            {"jsonrpc":"2.0","id":"stopped","result":[]}
        ]`))
	}))
	defer server.Close()
	adapter, err := New(server.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := adapter.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Statistics.DownloadSpeed != 1024 || snapshot.Statistics.Active != 1 || len(snapshot.Downloads) != 1 {
		t.Fatalf("snapshot = %#v", snapshot)
	}
	item := snapshot.Downloads[0]
	if item.Name != "title.mkv" || item.CompletedBytes != 500 || item.Status != "active" || len(item.Files) != 1 {
		t.Fatalf("download = %#v", item)
	}
	encoded, _ := json.Marshal(snapshot)
	for _, private := range []string{secret, "/private/downloads"} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("snapshot leaked %q: %s", private, encoded)
		}
	}
}

func TestInspectDownloadVerifiesExactCompletedGIDAndSelectedFiles(t *testing.T) {
	const secret = "completion-rpc-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
			t.Errorf("decode inspect call: %v", err)
			return
		}
		if call.Method != "aria2.tellStatus" || call.ID != "inspect" || len(call.Params) != 3 || call.Params[0] != "token:"+secret || call.Params[1] != "gid123" {
			t.Errorf("unexpected inspect call: %+v", call)
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"inspect","result":{"gid":"gid123","status":"complete","totalLength":"7","completedLength":"7","files":[{"path":"/trusted/ABP-123.mkv","length":"7","completedLength":"7","selected":"true"},{"path":"/trusted/sidecar.nfo","length":"4","completedLength":"4","selected":"false"}]}}`))
	}))
	defer server.Close()
	adapter, err := New(server.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := adapter.InspectDownload(context.Background(), "gid123")
	if err != nil {
		t.Fatal(err)
	}
	if completed.GID != "gid123" || completed.Status != "complete" || completed.TotalBytes != 7 || completed.CompletedBytes != 7 || len(completed.Files) != 1 || completed.Files[0].Path != "/trusted/ABP-123.mkv" {
		t.Fatalf("completed download = %+v", completed)
	}
}

func TestInspectDownloadRejectsIncompleteOrMismatchedResults(t *testing.T) {
	for name, result := range map[string]string{
		"wrong gid": `{"gid":"different","status":"complete","totalLength":"1","completedLength":"1","files":[{"path":"/ABP-123.mkv","length":"1","completedLength":"1","selected":"true"}]}`,
		"active":    `{"gid":"gid123","status":"active","totalLength":"1","completedLength":"1","files":[{"path":"/ABP-123.mkv","length":"1","completedLength":"1","selected":"true"}]}`,
		"partial":   `{"gid":"gid123","status":"complete","totalLength":"2","completedLength":"1","files":[{"path":"/ABP-123.mkv","length":"1","completedLength":"1","selected":"true"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"inspect","result":` + result + `}`))
			}))
			defer server.Close()
			adapter, err := New(server.URL, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = adapter.InspectDownload(context.Background(), "gid123"); err == nil {
				t.Fatal("accepted an unverified completion result")
			}
		})
	}
}

func TestReadBlocksRedirectsAndRedactsRPCFailures(t *testing.T) {
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/steal", http.StatusFound)
	}))
	defer redirect.Close()
	adapter, err := New(redirect.URL, "secret-value")
	if err != nil {
		t.Fatal(err)
	}
	_, err = adapter.Read(context.Background())
	var integrationErr *Error
	if !errors.As(err, &integrationErr) || integrationErr.Kind != ErrorUnavailable {
		t.Fatalf("redirect error = %#v", err)
	}
	if strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), "/steal") {
		t.Fatalf("error leaked remote data: %v", err)
	}

	for message, kind := range map[string]ErrorKind{
		"Unauthorized: token=top-secret": ErrorAuthentication,
		"internal password=private":      ErrorUnavailable,
	} {
		mapped := mapRPCError(&rpcError{Code: 1, Message: message})
		if !errors.As(mapped, &integrationErr) || integrationErr.Kind != kind {
			t.Errorf("mapRPCError(%q) = %v, want %s", message, mapped, kind)
		}
		if strings.Contains(mapped.Error(), "top-secret") || strings.Contains(mapped.Error(), "private") {
			t.Errorf("RPC error leaked message: %v", mapped)
		}
	}
}

func TestReadClassifiesForbiddenWithoutExposingResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "private proxy response with token-value", http.StatusForbidden)
	}))
	defer server.Close()
	adapter, err := New(server.URL, "token-value")
	if err != nil {
		t.Fatal(err)
	}
	_, err = adapter.Read(context.Background())
	var integrationErr *Error
	if !errors.As(err, &integrationErr) || integrationErr.Kind != ErrorForbidden {
		t.Fatalf("error = %v, want forbidden", err)
	}
	if strings.Contains(err.Error(), "private proxy") || strings.Contains(err.Error(), "token-value") {
		t.Fatalf("error exposed upstream response: %v", err)
	}
}

func TestReadRejectsMalformedProgressAndHonorsContextTimeout(t *testing.T) {
	malformed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[
            {"jsonrpc":"2.0","id":"global","result":{"downloadSpeed":"NaN","uploadSpeed":"0","numActive":"0","numWaiting":"0","numStopped":"0"}},
            {"jsonrpc":"2.0","id":"active","result":[]},
            {"jsonrpc":"2.0","id":"waiting","result":[]},
            {"jsonrpc":"2.0","id":"stopped","result":[]}
        ]`))
	}))
	defer malformed.Close()
	adapter, _ := New(malformed.URL, "")
	if _, err := adapter.Read(context.Background()); !errors.As(err, new(*Error)) {
		t.Fatalf("malformed response error = %v", err)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer slow.Close()
	adapter, _ = New(slow.URL, "")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := adapter.Read(ctx)
	var integrationErr *Error
	if !errors.As(err, &integrationErr) || integrationErr.Kind != ErrorTimeout {
		t.Fatalf("timeout error = %v", err)
	}
}
