package magnets

import (
	"context"
	"encoding/xml"
	"net/url"
	"strings"
)

type rssFeed struct {
	Items []rssItem `xml:"channel>item"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	Description string `xml:"description"`
	Seeders     string `xml:"https://sukebei.nyaa.si/xmlns/nyaa seeders"`
	InfoHash    string `xml:"https://sukebei.nyaa.si/xmlns/nyaa infoHash"`
	Size        string `xml:"https://sukebei.nyaa.si/xmlns/nyaa size"`
}

func (c *Client) searchBT4G(ctx context.Context, number string, matcher *stringMatcher) ([]Hit, error) {
	query := url.Values{}
	query.Set("q", number)
	query.Set("orderby", "relevance")
	query.Set("category", "all")
	query.Set("p", "1")
	query.Set("page", "rss")
	body, _, err := c.get(ctx, c.bt4gURL+"/search?"+query.Encode())
	if err != nil {
		return nil, err
	}
	return parseBT4G(body, matcher), nil
}

func parseBT4G(body []byte, matcher *stringMatcher) []Hit {
	var feed rssFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil
	}
	hits := make([]Hit, 0, len(feed.Items))
	for _, item := range feed.Items {
		title := cleanTitle(item.Title)
		if title == "" || !matcher.matches(title) {
			continue
		}
		magnet, hash, ok := parseMagnet(item.Link)
		if !ok {
			continue
		}
		sizeLabel, sizeBytes := parseSize(descriptionSize(item.Description))
		hits = append(hits, Hit{
			ID: hash, Title: title, Magnet: magnet, InfoHash: hash,
			Size: sizeLabel, SizeBytes: sizeBytes,
			Published: parsePublished(item.PubDate),
			PageURL:   safePageURL(item.GUID),
		})
		if len(hits) >= maxPerSource {
			break
		}
	}
	return hits
}

func descriptionSize(description string) string {
	parts := strings.Split(description, "<br>")
	if len(parts) < 2 {
		parts = strings.Split(description, "<br/>")
	}
	if len(parts) < 2 {
		return ""
	}
	return strings.TrimSpace(parts[1])
}
