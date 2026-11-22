package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxResponseBytes = 4 << 20

type API struct {
	base   *url.URL
	token  string
	client *http.Client
}

func NewAPI(rawURL, token string) (*API, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("AVDA_URL must be an http(s) URL without credentials, query, or fragment")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return &API{
		base: parsed, token: token,
		client: &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func (a *API) Get(ctx context.Context, endpoint string, out any) error {
	return a.request(ctx, http.MethodGet, endpoint, nil, out)
}

func (a *API) Post(ctx context.Context, endpoint string, body, out any) error {
	return a.request(ctx, http.MethodPost, endpoint, body, out)
}

func (a *API) request(ctx context.Context, method, endpoint string, body, out any) error {
	if strings.HasPrefix(endpoint, "//") || !strings.HasPrefix(endpoint, "/api/v1/") {
		return errors.New("invalid AVDA API endpoint")
	}
	requestURL := *a.base
	pathAndQuery := strings.SplitN(endpoint, "?", 2)
	requestURL.Path = strings.TrimRight(a.base.Path, "/") + pathAndQuery[0]
	requestURL.RawPath = ""
	requestURL.RawQuery = ""
	if len(pathAndQuery) == 2 {
		requestURL.RawQuery = pathAndQuery[1]
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return errors.New("could not encode AVDA request")
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL.String(), reader)
	if err != nil {
		return errors.New("could not create AVDA request")
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return errors.New("AVDA request cancelled or timed out")
		}
		return fmt.Errorf("cannot reach AVDA (%s)", a.base.Host)
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, maxResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return errors.New("could not read AVDA response")
	}
	if len(data) > maxResponseBytes {
		return errors.New("AVDA response exceeded the 4 MiB limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var problem struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &problem)
		if problem.Error.Code != "" {
			return fmt.Errorf("AVDA request failed (%d, %s)", resp.StatusCode, problem.Error.Code)
		}
		return fmt.Errorf("AVDA request failed (%d)", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("AVDA returned an invalid JSON response")
	}
	return nil
}
