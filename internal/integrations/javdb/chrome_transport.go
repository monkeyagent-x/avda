package javdb

import (
	"errors"
	"io"
	"net/http"

	fhttp "github.com/bogdanfinn/fhttp"
	tlsclient "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

// chromeTransport gives imported Cookie sessions the same Chrome TLS and
// HTTP/2 fingerprinting used by the legacy curl_cffi JavDB client.
type chromeTransport struct{ client tlsclient.HttpClient }

func NewChromeTransport() (http.RoundTripper, func(), error) {
	client, err := tlsclient.NewHttpClient(tlsclient.NewNoopLogger(),
		tlsclient.WithClientProfile(profiles.Chrome_150),
		tlsclient.WithTimeoutSeconds(120),
		tlsclient.WithNotFollowRedirects(),
		tlsclient.WithDisableHttp3(),
	)
	if err != nil {
		return nil, nil, err
	}
	return &chromeTransport{client: client}, client.CloseIdleConnections, nil
}

func (t *chromeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("missing JavDB request URL")
	}
	var body io.Reader
	if req.Body != nil {
		body = req.Body
	}
	converted, err := fhttp.NewRequestWithContext(req.Context(), req.Method, req.URL.String(), body)
	if err != nil {
		return nil, err
	}
	converted.Host = req.Host
	for key, values := range req.Header {
		converted.Header[key] = append([]string(nil), values...)
	}
	response, err := t.client.Do(converted)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		Status:        response.Status,
		StatusCode:    response.StatusCode,
		Proto:         response.Proto,
		ProtoMajor:    response.ProtoMajor,
		ProtoMinor:    response.ProtoMinor,
		Header:        http.Header(response.Header),
		Body:          response.Body,
		ContentLength: response.ContentLength,
		Request:       req,
	}, nil
}
