// Package javlibrary contains the narrowly scoped JavLibrary session and
// collection adapter used by optional workflow steps.
package javlibrary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const baseURL = "https://www.javlibrary.com"

var (
	ErrInvalidCookie   = errors.New("invalid JavLibrary cookie")
	ErrUnauthenticated = errors.New("JavLibrary session is not authenticated")
	ErrChallenge       = errors.New("JavLibrary request was challenged")
	ErrExactMatch      = errors.New("JavLibrary did not return one exact identifier match")
	ErrProtocol        = errors.New("JavLibrary response did not match the expected protocol")
	codePattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{1,39}$`)
)

// Client sends requests only to JavLibrary's canonical HTTPS host. Cookie
// values are kept in memory and are never included in errors or formatting.
type Client struct {
	http    *http.Client
	cookies []*http.Cookie
}

func New(cookieHeader string) (*Client, error) {
	if len(cookieHeader) == 0 || len(cookieHeader) > 64<<10 || strings.ContainsAny(cookieHeader, "\r\n\x00") {
		return nil, ErrInvalidCookie
	}
	line := strings.TrimSpace(cookieHeader)
	line = strings.TrimPrefix(strings.TrimPrefix(line, "Cookie:"), "cookie:")
	var cookies []*http.Cookie
	for _, part := range strings.Split(line, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || strings.TrimSpace(name) == "" || strings.TrimSpace(value) == "" {
			continue
		}
		cookies = append(cookies, &http.Cookie{Name: strings.TrimSpace(name), Value: strings.TrimSpace(value)})
	}
	foundUser, foundSession := false, false
	for _, c := range cookies {
		foundUser = foundUser || c.Name == "userid"
		foundSession = foundSession || c.Name == "session"
	}
	if !foundUser || !foundSession {
		return nil, ErrInvalidCookie
	}
	return &Client{http: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, cookies: cookies}, nil
}

func (c *Client) Close() {
	if c == nil {
		return
	}
	for _, cookie := range c.cookies {
		cookie.Value = ""
	}
	c.cookies = nil
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, referer string) (*http.Response, []byte, error) {
	if c == nil || c.http == nil {
		return nil, nil, ErrInvalidCookie
	}
	u, err := url.Parse(baseURL + path)
	if err != nil || u.Host != "www.javlibrary.com" || u.Scheme != "https" {
		return nil, nil, ErrProtocol
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, nil, ErrProtocol
	}
	for _, cookie := range c.cookies {
		req.AddCookie(cookie)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/124 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/json, */*; q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if method == http.MethodPost {
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	_ = resp.Body.Close()
	if err != nil || len(data) > 2<<20 {
		return resp, nil, ErrProtocol
	}
	text := strings.ToLower(string(data))
	if strings.Contains(text, "cf-chl-") || strings.Contains(text, "just a moment") || resp.StatusCode == http.StatusForbidden && strings.Contains(text, "cloudflare") {
		return resp, nil, ErrChallenge
	}
	return resp, data, nil
}

// Check performs a read-only request and reports authenticated only when the
// session cookies are accepted and the returned site page is structurally valid.
func (c *Client) Check(ctx context.Context) error {
	resp, data, err := c.do(ctx, http.MethodGet, "/en/", nil, "")
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return ErrUnauthenticated
	}
	if _, err := html.Parse(strings.NewReader(string(data))); err != nil {
		return ErrProtocol
	}
	return nil
}

// SetOwned sets the site's "owned" collection flag.
func (c *Client) SetOwned(ctx context.Context, code string) error {
	return c.setFavorite(ctx, code, "2")
}

// SetWanted adds an exact match to the site's "wanted" collection.
func (c *Client) SetWanted(ctx context.Context, code string) error {
	return c.setFavorite(ctx, code, "1")
}

func (c *Client) setFavorite(ctx context.Context, code, favoriteType string) error {
	code = strings.ToUpper(strings.TrimSpace(code))
	if !codePattern.MatchString(code) {
		return ErrExactMatch
	}
	path := "/en/vl_searchbyid.php?" + url.Values{"keyword": []string{code}}.Encode()
	resp, data, err := c.do(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return ErrUnauthenticated
	}
	doc, err := html.Parse(strings.NewReader(string(data)))
	if err != nil {
		return ErrProtocol
	}
	var exactIDs []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "video") {
			id, codeText := "", ""
			find(n, func(child *html.Node) bool {
				if child.Type != html.ElementNode {
					return false
				}
				if child.Data == "div" && hasClass(child, "id") {
					codeText = strings.ToUpper(strings.TrimSpace(textContent(child)))
				}
				if child.Data == "a" {
					for _, a := range child.Attr {
						if a.Key == "href" {
							id = parseAgentID(a.Val)
						}
					}
				}
				return false
			})
			if codeText == code && id != "" {
				exactIDs = append(exactIDs, id)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if len(exactIDs) != 1 {
		return ErrExactMatch
	}
	detailPath := "/en/?v=javli" + url.QueryEscape(exactIDs[0])
	detailURL := baseURL + detailPath
	resp, detail, err := c.do(ctx, http.MethodGet, detailPath, nil, "")
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return ErrUnauthenticated
	}
	detailDoc, err := html.Parse(strings.NewReader(string(detail)))
	if err != nil {
		return ErrProtocol
	}
	target := ""
	var favoriteControls *html.Node
	find(detailDoc, func(n *html.Node) bool {
		if n.Type == html.ElementNode && n.Data == "div" {
			for _, a := range n.Attr {
				if a.Key == "id" && a.Val == "video_favorite_edit" {
					favoriteControls = n
					return true
				}
			}
		}
		return false
	})
	if favoriteControls == nil {
		return ErrProtocol
	}
	find(favoriteControls, func(n *html.Node) bool {
		if n.Type == html.ElementNode && n.Data == "a" {
			linkType, linkTarget := "", ""
			for _, a := range n.Attr {
				if a.Key == "href" {
					if u, e := url.Parse(a.Val); e == nil {
						linkType = u.Query().Get("type")
						linkTarget = u.Query().Get("targetid")
					}
				}
				if a.Key == "data-type" {
					linkType = a.Val
				}
				if a.Key == "data-targetid" {
					linkTarget = a.Val
				}
			}
			if linkType == favoriteType && validTarget(linkTarget) {
				target = linkTarget
			}
		}
		return false
	})
	if target == "" {
		return ErrProtocol
	}
	form := url.Values{"type": {favoriteType}, "targetid": {target}}
	resp, result, err := c.do(ctx, http.MethodPost, "/ajax/ajax_cv_favoriteadd.php", strings.NewReader(form.Encode()), detailURL)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: HTTP %d", ErrProtocol, resp.StatusCode)
	}
	var payload struct {
		Error int `json:"ERROR"`
	}
	if err := json.Unmarshal(result, &payload); err != nil || payload.Error != 1 {
		return ErrProtocol
	}
	return nil
}

func validTarget(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func parseAgentID(href string) string {
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	v := u.Query().Get("v")
	if strings.HasPrefix(v, "javli") && validTarget(strings.TrimPrefix(v, "javli")) {
		return strings.TrimPrefix(v, "javli")
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, v := range strings.Fields(a.Val) {
				if v == class {
					return true
				}
			}
		}
	}
	return false
}

func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		for child := x.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)
	return b.String()
}

func find(n *html.Node, visit func(*html.Node) bool) {
	if visit(n) {
		return
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		find(child, visit)
	}
}
