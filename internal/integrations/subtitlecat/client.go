// Package subtitlecat searches and downloads existing SubtitleCat SRT files.
// It intentionally does not invoke SubtitleCat's browser-side translation UI.
package subtitlecat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/html"

	"avda/internal/metadata"
)

const (
	baseURL             = "https://www.subtitlecat.com"
	searchBodyLimit     = 2 << 20
	subtitleBodyLimit   = 4 << 20
	maxSearchResults    = 40
	maxDetailLookups    = 20
	maxSearchResultText = 500
)

var (
	detailPathRE   = regexp.MustCompile(`^/subs/[0-9]+/[^/]+\.html$`)
	subtitlePathRE = regexp.MustCompile(`^/subs/[0-9]+/[^/]+\.srt$`)
	timecodeRE     = regexp.MustCompile(`(?m)^\s*\d{1,2}:\d{2}:\d{2}[,.]\d{3}\s*-->\s*\d{1,2}:\d{2}:\d{2}[,.]\d{3}`)
)

type Provider interface {
	Search(context.Context, string) (SearchResult, error)
	Download(context.Context, string, string, string) (Download, error)
}

type Client struct {
	http *http.Client
}

type Language struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

type Candidate struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	SourceURL   string     `json:"source_url"`
	Languages   []Language `json:"languages"`
}

type SearchResult struct {
	Items     []Candidate `json:"items"`
	Checked   int         `json:"checked"`
	Truncated bool        `json:"truncated,omitempty"`
	Warnings  []string    `json:"warnings,omitempty"`
}

type Download struct {
	Data      []byte
	Language  string
	Filename  string
	SourceURL string
	SHA256    string
}

func NewClient(client *http.Client) *Client {
	if client == nil {
		client = &http.Client{
			Timeout: 20 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 4 || !validHost(req.URL) || req.URL.Scheme != "https" {
					return http.ErrUseLastResponse
				}
				return nil
			},
		}
	}
	return &Client{http: client}
}

func ValidLanguage(code string) bool {
	switch code {
	case "zh", "zh-CN", "zh-TW":
		return true
	default:
		return false
	}
}

func (c *Client) Search(ctx context.Context, number string) (SearchResult, error) {
	var result SearchResult
	number = metadata.NormalizeNumber(number)
	if err := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: number}); err != nil {
		return result, errors.New("请提供格式正确的作品番号")
	}
	query := url.Values{"search": []string{number}}
	body, err := c.get(ctx, baseURL+"/index.php?"+query.Encode(), searchBodyLimit)
	if err != nil {
		return result, err
	}
	links, err := parseSearchResults(body, number)
	if err != nil {
		return result, err
	}
	result.Items = make([]Candidate, 0, len(links))
	if len(links) > maxSearchResults {
		links = links[:maxSearchResults]
		result.Truncated = true
	}
	limit := len(links)
	if limit > maxDetailLookups {
		limit = maxDetailLookups
		result.Truncated = true
	}
	for _, candidate := range links[:limit] {
		if err := ctx.Err(); err != nil {
			return result, errors.New("字幕搜索已取消或超时")
		}
		result.Checked++
		detail, fetchErr := c.get(ctx, baseURL+candidate.ID, searchBodyLimit)
		if fetchErr != nil {
			result.Warnings = append(result.Warnings, "部分字幕详情暂时无法读取")
			continue
		}
		languages, parseErr := parseLanguages(detail)
		if parseErr != nil {
			result.Warnings = append(result.Warnings, "部分字幕详情格式无法识别")
			continue
		}
		if len(languages) == 0 {
			continue
		}
		candidate.Languages = languages
		candidate.SourceURL = baseURL + candidate.ID
		result.Items = append(result.Items, candidate)
	}
	if len(links) > limit {
		result.Truncated = true
	}
	return result, nil
}

func (c *Client) Download(ctx context.Context, number, candidateID, language string) (Download, error) {
	var result Download
	number = metadata.NormalizeNumber(number)
	if err := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: number}); err != nil {
		return result, errors.New("请提供格式正确的作品番号")
	}
	if !ValidLanguage(language) {
		return result, errors.New("字幕语言不受支持")
	}
	cleanPath, err := validateCandidateID(candidateID)
	if err != nil {
		return result, errors.New("字幕候选已失效，请重新搜索")
	}
	pattern, err := numberPattern(number)
	if err != nil || !pattern.MatchString(pathBase(cleanPath)) {
		return result, errors.New("字幕候选与作品番号不匹配，请重新搜索")
	}
	detail, err := c.get(ctx, baseURL+cleanPath, searchBodyLimit)
	if err != nil {
		return result, err
	}
	files, err := parseLanguageFiles(detail)
	if err != nil {
		return result, err
	}
	fileURL, ok := files[language]
	if !ok {
		return result, errors.New("该字幕候选已没有所选语言文件，请重新搜索")
	}
	body, err := c.get(ctx, fileURL, subtitleBodyLimit)
	if err != nil {
		return result, err
	}
	if err := validateSRT(body); err != nil {
		return result, err
	}
	sum := sha256.Sum256(body)
	result.Data = body
	result.Language = language
	result.Filename = pathBase(fileURL)
	result.SourceURL = fileURL
	result.SHA256 = hex.EncodeToString(sum[:])
	return result, nil
}

func (c *Client) get(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || !validHost(u) || u.User != nil {
		return nil, errors.New("字幕来源地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("无法创建字幕来源请求")
	}
	req.Header.Set("User-Agent", "AVDA subtitle integration")
	req.Header.Set("Accept", "text/html, text/plain, application/x-subrip, */*;q=0.5")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("字幕来源请求超时或已取消")
		}
		return nil, errors.New("无法连接 SubtitleCat")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("SubtitleCat 返回 HTTP %d", resp.StatusCode)
	}
	if resp.Request != nil && (resp.Request.URL.Scheme != "https" || !validHost(resp.Request.URL)) {
		return nil, errors.New("字幕来源跳转到了不受支持的地址")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errors.New("读取字幕来源响应失败")
	}
	if int64(len(body)) > limit {
		return nil, errors.New("SubtitleCat 响应超过大小限制")
	}
	return body, nil
}

func validHost(u *url.URL) bool {
	if u == nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "www.subtitlecat.com", "subtitlecat.com":
		return u.Port() == ""
	default:
		return false
	}
}

func parseSearchResults(body []byte, number string) ([]Candidate, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("SubtitleCat 搜索结果格式无法识别")
	}
	pattern, err := numberPattern(number)
	if err != nil {
		return nil, errors.New("作品番号格式无效")
	}
	items := []Candidate{}
	seen := map[string]bool{}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "a" {
			href := attribute(node, "href")
			id, valid := validateCandidateID(href)
			if valid == nil && !seen[id] {
				title := cleanText(node)
				row := node
				for row != nil && !(row.Type == html.ElementNode && row.Data == "tr") {
					row = row.Parent
				}
				description := ""
				if row != nil {
					description = cleanText(row)
				}
				if title != "" && pattern.MatchString(title+" "+pathBase(id)) {
					if len(description) > maxSearchResultText {
						description = description[:maxSearchResultText]
					}
					items = append(items, Candidate{ID: id, Title: title, Description: description})
					seen[id] = true
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return items, nil
}

func numberPattern(number string) (*regexp.Regexp, error) {
	parts := strings.FieldsFunc(strings.ToUpper(number), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(parts) == 0 {
		return nil, errors.New("empty code")
	}
	quoted := make([]string, len(parts))
	for i, part := range parts {
		quoted[i] = regexp.QuoteMeta(part)
	}
	return regexp.Compile(`(?i)(?:^|[^a-z0-9])` + strings.Join(quoted, `[-_.\s]*`) + `(?:$|[^a-z0-9])`)
}

func parseLanguages(body []byte) ([]Language, error) {
	files, err := parseLanguageFiles(body)
	if err != nil {
		return nil, err
	}
	items := make([]Language, 0, len(files))
	for _, code := range []string{"zh-CN", "zh-TW", "zh"} {
		if _, ok := files[code]; !ok {
			continue
		}
		label := map[string]string{"zh-CN": "简体中文", "zh-TW": "繁体中文", "zh": "中文（未标注地区）"}[code]
		items = append(items, Language{Code: code, Label: label})
	}
	return items, nil
}

func parseLanguageFiles(body []byte) (map[string]string, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("SubtitleCat 字幕详情格式无法识别")
	}
	files := map[string]string{}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "a" {
			href := attribute(node, "href")
			code := languageFromLink(attribute(node, "id"), href)
			if code != "" {
				if fileURL, ok := validSubtitleURL(href); ok {
					files[code] = fileURL
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return files, nil
}

func languageFromLink(id, href string) string {
	value := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "download_")
	if value == strings.ToLower(strings.TrimSpace(id)) || value == "" {
		base := strings.TrimSuffix(pathBase(href), ".srt")
		if index := strings.LastIndex(base, "-"); index >= 0 {
			value = base[index+1:]
		}
	}
	value = strings.ReplaceAll(value, "_", "-")
	switch value {
	case "zh", "zho", "chi":
		return "zh"
	case "zh-cn", "zh-hans", "sc", "cn":
		return "zh-CN"
	case "zh-tw", "zh-hant", "tc", "tw":
		return "zh-TW"
	default:
		return ""
	}
}

func validSubtitleURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	if u.IsAbs() {
		if u.Scheme != "https" || !validHost(u) || u.User != nil {
			return "", false
		}
	} else if u.Host != "" || u.Scheme != "" {
		return "", false
	}
	if u.RawQuery != "" || u.Fragment != "" || !subtitlePathRE.MatchString(u.Path) {
		return "", false
	}
	return baseURL + u.EscapedPath(), true
}

func validateCandidateID(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("empty subtitle candidate")
	}
	u, err := url.Parse(raw)
	if err != nil || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", errors.New("invalid candidate")
	}
	if u.IsAbs() {
		if u.Scheme != "https" || !validHost(u) {
			return "", errors.New("unsupported candidate host")
		}
	} else if u.Host != "" || u.Scheme != "" {
		return "", errors.New("invalid candidate origin")
	} else if strings.HasPrefix(u.Path, "subs/") {
		u.Path = "/" + u.Path
	}
	if !detailPathRE.MatchString(u.Path) || strings.Contains(u.Path, "\\") {
		return "", errors.New("invalid candidate path")
	}
	return u.EscapedPath(), nil
}

func cleanText(node *html.Node) string {
	var builder strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			builder.WriteByte(' ')
			builder.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return strings.Join(strings.Fields(builder.String()), " ")
}

func attribute(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return attr.Val
		}
	}
	return ""
}

func validateSRT(body []byte) error {
	if len(body) == 0 || len(body) > subtitleBodyLimit || bytes.IndexByte(body[:min(len(body), 4096)], 0) >= 0 {
		return errors.New("下载内容不是可用的 SRT 字幕")
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(body, []byte{0xef, 0xbb, 0xbf}))
	lower := bytes.ToLower(trimmed)
	if len(trimmed) == 0 || bytes.HasPrefix(lower, []byte("<!doctype html")) || bytes.HasPrefix(lower, []byte("<html")) || !timecodeRE.Match(trimmed) {
		return errors.New("下载内容不是可用的 SRT 字幕")
	}
	return nil
}

func pathBase(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "subtitle.srt"
	}
	base, err := url.PathUnescape(path.Base(u.Path))
	if err != nil || base == "" || base == "." || base == "/" {
		return "subtitle.srt"
	}
	return base
}
