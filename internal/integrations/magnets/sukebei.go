package magnets

import (
	"context"
	"encoding/xml"
	"net/url"
	"strconv"
	"strings"
)

func (c *Client) searchSukebei(ctx context.Context, number string, matcher *stringMatcher) ([]Hit, error) {
	query := url.Values{}
	query.Set("page", "rss")
	query.Set("q", number)
	query.Set("c", "0_0")
	query.Set("f", "0")
	body, _, err := c.get(ctx, c.sukebeiURL+"/?"+query.Encode())
	if err != nil {
		return nil, err
	}
	return parseSukebei(body, matcher), nil
}

func parseSukebei(body []byte, matcher *stringMatcher) []Hit {
	var feed rssFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil
	}
	hits := make([]Hit, 0, len(feed.Items))
	for _, item := range feed.Items {
		title := cleanTitle(item.Title)
		hash := strings.ToLower(strings.TrimSpace(item.InfoHash))
		if title == "" || !matcher.matches(title) || !validHash(hash) {
			continue
		}
		sizeLabel, sizeBytes := parseSize(item.Size)
		hit := Hit{
			ID: hash, Title: title, Magnet: buildMagnet(hash, title), InfoHash: hash,
			Size: sizeLabel, SizeBytes: sizeBytes,
			Published: parsePublished(item.PubDate),
			PageURL:   safePageURL(item.GUID),
		}
		if seeders, err := strconv.Atoi(strings.TrimSpace(item.Seeders)); err == nil && seeders >= 0 {
			hit.Seeders = intPtr(seeders)
		}
		hits = append(hits, hit)
		if len(hits) >= maxPerSource {
			break
		}
	}
	return hits
}
