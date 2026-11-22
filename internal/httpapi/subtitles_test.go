package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"avda/internal/files"
	"avda/internal/integrations/subtitlecat"
	"avda/internal/store"
)

type fakeSubtitleProvider struct {
	searchNumber string
	result       subtitlecat.SearchResult
	download     subtitlecat.Download
	searchErr    error
	downloadErr  error
}

func (f *fakeSubtitleProvider) Search(_ context.Context, number string) (subtitlecat.SearchResult, error) {
	f.searchNumber = number
	return f.result, f.searchErr
}

func (f *fakeSubtitleProvider) Download(_ context.Context, _, _ string, language string) (subtitlecat.Download, error) {
	f.download.Language = language
	return f.download, f.downloadErr
}

func TestSubtitleSearchAPIValidatesAndReturnsProviderResults(t *testing.T) {
	provider := &fakeSubtitleProvider{result: subtitlecat.SearchResult{Items: []subtitlecat.Candidate{{ID: "/subs/1/IPX-535.zh.html", Title: "IPX-535.zh"}}}}
	h := testServer(t, Options{Subtitles: provider})
	response := req(h, http.MethodPost, "/api/v1/subtitles/search", `{"number":"ipx-535"}`)
	if response.Code != http.StatusOK || provider.searchNumber != "IPX-535" {
		t.Fatalf("unexpected search response %d %s", response.Code, response.Body.String())
	}
	var result subtitlecat.SearchResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Items) != 1 {
		t.Fatalf("unexpected decoded result: %+v %v", result, err)
	}
	for _, body := range []string{`{"number":"not-a-code"}`, `{"number":"IPX-535","extra":true}`} {
		if response := req(h, http.MethodPost, "/api/v1/subtitles/search", body); response.Code != http.StatusBadRequest {
			t.Fatalf("invalid request accepted: %d %s", response.Code, response.Body.String())
		}
	}
}

func TestSubtitleDownloadOperationPublishesAndRecordsResult(t *testing.T) {
	root := t.TempDir()
	video := filepath.Join(root, "IPX-535.mkv")
	if err := os.WriteFile(video, []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "subtitle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	provider := &fakeSubtitleProvider{download: subtitlecat.Download{Data: []byte("srt fixture"), Language: "zh-CN", SHA256: "digest", SourceURL: "https://www.subtitlecat.com/subs/1/IPX-535.zh-CN.srt"}}
	s := &server{
		store:          st,
		opts:           Options{FileConfig: files.Config{ImportRoot: root}},
		operationSlots: make(chan struct{}, 4),
	}
	s.opts.Subtitles = provider
	input := subtitleDownloadInput{Number: "IPX-535", Root: "import", VideoPath: "IPX-535.mkv", CandidateID: "/subs/1/IPX-535.zh.html", Language: "zh-CN"}
	encoded, _ := json.Marshal(input)
	operation, err := st.CreateOperation(store.NewOperation{Kind: "subtitles.download", MediaKey: input.Number, Input: encoded, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	s.executeSubtitleDownloadOperation(context.Background(), operation.ID, encoded)
	completed, err := st.GetOperation(operation.ID)
	if err != nil || completed.Status != "succeeded" {
		t.Fatalf("download operation did not finish: %+v, %v", completed, err)
	}
	var result subtitleDownloadResult
	if err := json.Unmarshal(completed.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.SubtitlePath != "IPX-535.zh-CN.srt" || result.Provider != "SubtitleCat" || result.Number != input.Number {
		t.Fatalf("unexpected operation result: %+v", result)
	}
	data, err := os.ReadFile(filepath.Join(root, result.SubtitlePath))
	if err != nil || string(data) != "srt fixture" {
		t.Fatalf("subtitle was not written: %q %v", data, err)
	}
}

func TestSubtitleDownloadAPIRequiresAnExistingVideo(t *testing.T) {
	provider := &fakeSubtitleProvider{}
	root := t.TempDir()
	h := testServer(t, Options{FileConfig: files.Config{ImportRoot: root}, Subtitles: provider})
	body := `{"number":"IPX-535","root":"import","video_path":"IPX-535.mkv","candidate_id":"/subs/1/IPX-535.zh.html","language":"zh-CN"}`
	st, err := store.Open(filepath.Join(t.TempDir(), "invalid-video.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h = New(st, Options{FileConfig: files.Config{ImportRoot: root}, Subtitles: provider})
	if response := req(h, http.MethodPost, "/api/v1/operations/subtitle-download", body); response.Code != http.StatusBadRequest {
		t.Fatalf("missing video path accepted: %d %s", response.Code, response.Body.String())
	}
}
