package javdb

import (
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
)

const (
	maxImportBytes = 64 << 10
	maxCookieCount = 128
)

// cookieImport is deliberately opaque: the only exported operation which
// consumes it is NewCookieSession, and its formatting methods never print
// credentials.
type cookieImport struct {
	originHost string
	cookies    []http.Cookie
	headers    http.Header
}

func (c cookieImport) String() string { return "JavDBCookieImport{credentials:redacted}" }
func (c cookieImport) GoString() string {
	return "javdb.cookieImport{credentials:redacted}"
}

// parseCookieInput accepts either a raw Cookie header (implicitly scoped to
// javdb.com) or copied cURL text. cURL is tokenized as data and is never run.
// For cURL, exactly one HTTPS URL on javdb.com or one of its subdomains is
// required, so Cookie data copied from another site is rejected.
func parseCookieInput(input string) (cookieImport, error) {
	if !isCurlInput(strings.TrimSpace(input)) && strings.ContainsAny(input, "\r\n\x00") {
		return cookieImport{}, errInvalidCookieInput
	}
	input = strings.TrimSpace(input)
	if input == "" || len(input) > maxImportBytes {
		return cookieImport{}, errInvalidCookieInput
	}

	var raw string
	var headers http.Header
	originHost := javdbHost
	if isCurlInput(input) {
		var err error
		originHost, raw, headers, err = parseCurlCookie(input)
		if err != nil {
			return cookieImport{}, err
		}
	} else {
		raw = input
		if name, value, ok := strings.Cut(raw, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "cookie") {
			raw = value
		}
	}

	cookies, err := parseCookieHeader(raw)
	if err != nil {
		return cookieImport{}, err
	}
	return cookieImport{originHost: originHost, cookies: cookies, headers: headers}, nil
}

func isCurlInput(input string) bool {
	first := input
	if i := strings.IndexAny(first, " \t\r\n"); i >= 0 {
		first = first[:i]
	}
	return first == "curl" || path.Base(first) == "curl"
}

func parseCookieHeader(raw string) ([]http.Cookie, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\r\n\x00") || len(raw) > maxImportBytes {
		return nil, errInvalidCookieInput
	}
	segments := strings.Split(raw, ";")
	if len(segments) > maxCookieCount+1 {
		return nil, errInvalidCookieInput
	}
	cookies := make([]http.Cookie, 0, len(segments))
	seen := make(map[string]struct{}, len(segments))
	for _, segment := range segments {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		name, value, ok := strings.Cut(segment, "=")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !ok || !validCookieName(name) {
			return nil, errInvalidCookieInput
		}
		if _, exists := seen[name]; exists {
			return nil, errInvalidCookieInput
		}
		seen[name] = struct{}{}

		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		for i := 0; i < len(value); i++ {
			if !validCookieOctet(value[i]) {
				return nil, errInvalidCookieInput
			}
		}
		cookie := http.Cookie{Name: name, Value: value}
		if err := cookie.Valid(); err != nil {
			return nil, errInvalidCookieInput
		}
		cookies = append(cookies, cookie)
	}
	if len(cookies) == 0 || len(cookies) > maxCookieCount {
		return nil, errInvalidCookieInput
	}
	return cookies, nil
}

func validCookieName(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c))) {
			return false
		}
	}
	return true
}

func validCookieOctet(c byte) bool {
	return c == 0x21 || c >= 0x23 && c <= 0x2b || c >= 0x2d && c <= 0x3a || c >= 0x3c && c <= 0x5b || c >= 0x5d && c <= 0x7e
}

func parseCurlCookie(input string) (string, string, http.Header, error) {
	tokens, err := tokenizeCurl(input)
	if err != nil || len(tokens) < 2 || path.Base(tokens[0]) != "curl" {
		return "", "", nil, errInvalidCookieInput
	}
	var urls []string
	var cookieValues []string
	requestHeaders := make(http.Header)
	for i := 1; i < len(tokens); i++ {
		token := tokens[i]
		if token == "" {
			continue
		}
		switch {
		case token == "-H" || token == "--header" || token == "-b" || token == "--cookie" || token == "--url":
			if i+1 >= len(tokens) {
				return "", "", nil, errInvalidCookieInput
			}
			i++
			arg := tokens[i]
			if token == "--url" {
				urls = append(urls, arg)
			} else if token == "-b" || token == "--cookie" {
				if strings.HasPrefix(arg, "@") {
					return "", "", nil, errInvalidCookieInput
				}
				cookieValues = append(cookieValues, arg)
			} else {
				captureCurlHeader(requestHeaders, arg, &cookieValues)
			}
		case strings.HasPrefix(token, "--header="):
			captureCurlHeader(requestHeaders, strings.TrimPrefix(token, "--header="), &cookieValues)
		case strings.HasPrefix(token, "--cookie="):
			arg := strings.TrimPrefix(token, "--cookie=")
			if strings.HasPrefix(arg, "@") {
				return "", "", nil, errInvalidCookieInput
			}
			cookieValues = append(cookieValues, arg)
		case strings.HasPrefix(token, "--url="):
			urls = append(urls, strings.TrimPrefix(token, "--url="))
		case strings.HasPrefix(token, "-H") && len(token) > 2:
			captureCurlHeader(requestHeaders, strings.TrimPrefix(token, "-H"), &cookieValues)
		case strings.HasPrefix(token, "-b") && len(token) > 2:
			arg := strings.TrimPrefix(token, "-b")
			if strings.HasPrefix(arg, "@") {
				return "", "", nil, errInvalidCookieInput
			}
			cookieValues = append(cookieValues, arg)
		case strings.HasPrefix(token, "-"):
			if err := consumeIgnoredCurlOption(tokens, &i); err != nil {
				return "", "", nil, err
			}
		default:
			urls = append(urls, token)
		}
	}
	if len(urls) != 1 || len(cookieValues) == 0 {
		return "", "", nil, errInvalidCookieInput
	}
	parsed, err := url.Parse(urls[0])
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" && parsed.Port() != "443" || !isJavDBHost(parsed.Hostname()) {
		return "", "", nil, errInvalidCookieInput
	}
	return strings.ToLower(parsed.Hostname()), strings.Join(cookieValues, "; "), requestHeaders, nil
}

func captureCurlHeader(headers http.Header, raw string, cookieValues *[]string) {
	key, value, ok := strings.Cut(raw, ":")
	if !ok {
		return
	}
	key = strings.TrimSpace(key)
	value = strings.TrimSpace(value)
	if strings.EqualFold(key, "cookie") {
		*cookieValues = append(*cookieValues, value)
		return
	}
	if !isImportedBrowserHeader(key) || len(value) > 4096 || strings.ContainsAny(value, "\r\n\x00") {
		return
	}
	headers.Set(http.CanonicalHeaderKey(key), value)
}

var importedBrowserHeaderNames = []string{
	"User-Agent",
	"Sec-Ch-Ua",
	"Sec-Ch-Ua-Mobile",
	"Sec-Ch-Ua-Platform",
	"Sec-Ch-Ua-Arch",
	"Sec-Ch-Ua-Bitness",
	"Sec-Ch-Ua-Full-Version",
	"Sec-Ch-Ua-Full-Version-List",
	"Sec-Ch-Ua-Model",
	"Sec-Ch-Ua-Platform-Version",
	"Accept-Language",
	"Dnt",
}

func isImportedBrowserHeader(name string) bool {
	for _, allowed := range importedBrowserHeaderNames {
		if strings.EqualFold(strings.TrimSpace(name), allowed) {
			return true
		}
	}
	return false
}

func consumeIgnoredCurlOption(tokens []string, index *int) error {
	token := tokens[*index]
	withValue := map[string]bool{
		"-A": true, "--user-agent": true, "-e": true, "--referer": true,
		"-X": true, "--request": true, "-o": true, "--output": true,
		"-d": true, "--data": true, "--data-raw": true, "--data-binary": true,
		"--data-urlencode": true, "-u": true, "--user": true,
		"-x": true, "--proxy": true, "--connect-to": true, "--resolve": true,
		"--max-time": true, "--connect-timeout": true, "--retry": true,
		"--cacert": true, "--cert": true, "--key": true,
	}
	if strings.HasPrefix(token, "--") && strings.Contains(token, "=") {
		name, _, _ := strings.Cut(token, "=")
		if withValue[name] {
			return nil
		}
		return errInvalidCookieInput
	}
	if withValue[token] {
		if *index+1 >= len(tokens) {
			return errInvalidCookieInput
		}
		*index++
		return nil
	}
	noValue := map[string]bool{
		"-s": true, "-S": true, "-i": true, "-I": true, "-L": true,
		"-G": true, "--location": true, "--compressed": true, "--insecure": true,
		"-k": true, "--silent": true, "--show-error": true, "--include": true,
		"--head": true, "--get": true, "--http1.1": true, "--http2": true,
		"--path-as-is": true, "--globoff": true, "--fail": true,
	}
	if noValue[token] {
		return nil
	}
	return errInvalidCookieInput
}

func tokenizeCurl(input string) ([]string, error) {
	var tokens []string
	var current strings.Builder
	var quote byte
	escaped := false
	started := false
	for i := 0; i < len(input); i++ {
		c := input[i]
		if escaped {
			if c == '\n' {
				escaped = false
				continue
			}
			if c == '\r' && i+1 < len(input) && input[i+1] == '\n' {
				i++
				escaped = false
				continue
			}
			current.WriteByte(c)
			started = true
			escaped = false
			continue
		}
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			} else {
				current.WriteByte(c)
			}
			continue
		}
		if quote == '"' {
			switch c {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				current.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			started = true
		case '\\':
			escaped = true
		case '\n', '\r':
			return nil, errInvalidCookieInput
		case ';', '|', '&', '<', '>', '`':
			return nil, errInvalidCookieInput
		case '$':
			return nil, errInvalidCookieInput
		case ' ', '\t':
			if started {
				tokens = append(tokens, current.String())
				current.Reset()
				started = false
			}
		default:
			current.WriteByte(c)
			started = true
		}
	}
	if escaped || quote != 0 {
		return nil, errInvalidCookieInput
	}
	if started {
		tokens = append(tokens, current.String())
	}
	return tokens, nil
}

var errInvalidCookieInput = fmt.Errorf("invalid JavDB Cookie input")
