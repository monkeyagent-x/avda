package files

import "testing"

func TestParseMediaIdentityHandlesPrefixesVariantsAndCompactNumbers(t *testing.T) {
	tests := []struct {
		name           string
		wantNumber     string
		wantConfidence string
		wantUnknown    string
	}{
		{name: "STARS-435-LTX.strm", wantNumber: "STARS-435", wantConfidence: "recognized"},
		{name: "EBOD-526-LTX-C-1080p.mp4", wantNumber: "EBOD-526", wantConfidence: "recognized"},
		{name: "SNOS-315-U.mkv", wantNumber: "SNOS-315", wantConfidence: "recognized"},
		{name: "IPX-535-UC-CD1.mp4", wantNumber: "IPX-535", wantConfidence: "recognized"},
		{name: "[ThZu.Cc] [1080p] hhd800.com@STAR-886-LTX.mp4", wantNumber: "STAR-886", wantConfidence: "recognized"},
		{name: "【中文字幕】ABP-012-LEAK.mp4", wantNumber: "ABP-012", wantConfidence: "recognized"},
		{name: "2024-01 IPX-535.mp4", wantNumber: "IPX-535", wantConfidence: "recognized"},
		{name: "IPX535.mp4", wantNumber: "IPX-535", wantConfidence: "recognized"},
		{name: "459TEN-031-LTX.strm", wantNumber: "459TEN-031", wantConfidence: "recognized"},
		{name: "SNOS-315-CUSTOM.mkv", wantNumber: "SNOS-315", wantConfidence: "needs_review", wantUnknown: "CUSTOM"},
		{name: "123-456.mp4", wantNumber: "", wantConfidence: "none"},
		{name: "movie.mp4", wantNumber: "", wantConfidence: "none"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseMediaIdentity(tc.name)
			if got.Number != tc.wantNumber || got.Confidence != tc.wantConfidence || got.UnknownSuffix != tc.wantUnknown {
				t.Fatalf("ParseMediaIdentity(%q) = %+v, want number=%q confidence=%q unknown=%q",
					tc.name, got, tc.wantNumber, tc.wantConfidence, tc.wantUnknown)
			}
		})
	}
}
