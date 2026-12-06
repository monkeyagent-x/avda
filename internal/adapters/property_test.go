package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/quick"

	"avda/internal/metadata"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func jsonResponse(status int, body any) *http.Response {
	b, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

// TestPropertyR18DevMissingDVDIDMatchesContentID turns the 2026-10-31 SNOS-315
// R18.dev regression into a property test: when R18.dev returns a matching
// content_id with an empty dvd_id, lookup must succeed; when dvd_id is non-empty
// and differs from the requested number, it must return IdentityConflict (never
// collapsed to Unavailable).
func TestPropertyR18DevMissingDVDIDMatchesContentID(t *testing.T) {
	prop := func(prefixSeed uint32, num uint16, mismatch bool) bool {
		letters := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		var b strings.Builder
		v := prefixSeed
		for i := 0; i < 4; i++ {
			b.WriteByte(letters[v%26])
			v /= 26
		}
		prefix := b.String()
		digits := fmt.Sprintf("%03d", num%1000)
		requested := prefix + "-" + digits
		contentID := strings.ToLower(prefix) + "00" + digits

		reportedDVDID := ""
		if mismatch {
			reportedDVDID = "OTHER-999"
		}

		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "dvd_id=") {
					return jsonResponse(http.StatusOK, r18Movie{
						ContentID: contentID,
						DVDID:     reportedDVDID,
					}), nil
				}
				if strings.Contains(req.URL.Path, "combined="+contentID) {
					return jsonResponse(http.StatusOK, r18Movie{
						ContentID: contentID,
						DVDID:     reportedDVDID,
						TitleJA:   "测试作品 " + requested,
					}), nil
				}
				return jsonResponse(http.StatusNotFound, map[string]string{}), nil
			}),
		}

		adapter := NewR18Dev(client)
		candidates, err := adapter.Lookup(context.Background(), metadata.MetadataQuery{
			MediaType: "jav",
			Number:    requested,
		})
		if mismatch {
			var mErr *metadata.Error
			return errors.As(err, &mErr) && mErr.Kind == metadata.IdentityConflict
		}
		return err == nil && len(candidates) == 1 && candidates[0].Metadata.Number == requested
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatalf("R18.dev identity property failed: %v", err)
	}
}
