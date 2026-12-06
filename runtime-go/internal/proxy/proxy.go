// Package proxy performs outbound HTTP on behalf of the browser frontend.
//
// The web build cannot call third-party APIs directly: most AI providers and
// campus services do not send CORS headers. In the desktop app this is handled
// by Tauri's http plugin; here the request is relayed through the service, which
// also lets us keep the API key out of the page when the caller prefers.
//
// Guard rails: http/https only, loopback allowed (the OCS relay runs on the
// same host), other private ranges blocked, bounded body size and timeout.
package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MaxResponse caps the relayed response body (32 MiB).
const MaxResponse int64 = 32 << 20

// MaxRequest caps the relayed request body (16 MiB).
const MaxRequest int64 = 16 << 20

// Timeout bounds one relayed call.
const Timeout = 90 * time.Second

// Request is the JSON payload the frontend sends.
type Request struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"` // text or base64, see BodyBase64
	Base64  bool              `json:"base64"`
}

// Response mirrors what the page needs to build a fetch Response.
type Response struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
	Base64  bool              `json:"base64"`
	URL     string            `json:"url"`
}

// ErrBlocked reports a rejected destination.
var ErrBlocked = errors.New("目标地址不允许访问")

// Client is the relay, reusable across requests.
type Client struct {
	http *http.Client
}

// New builds a relay with the standard guard rails.
func New() *Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}
	return &Client{http: &http.Client{
		Transport: transport,
		Timeout:   Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("重定向次数过多")
			}
			return checkHost(req.URL)
		},
	}}
}

// Do performs one relayed request.
func (c *Client) Do(ctx context.Context, in Request) (*Response, error) {
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("无效的地址")
	}
	if err := checkURL(u); err != nil {
		return nil, err
	}

	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodGet
	}

	var body io.Reader
	if in.Body != "" {
		raw, decodeErr := decodeBody(in)
		if decodeErr != nil {
			return nil, decodeErr
		}
		if int64(len(raw)) > MaxRequest {
			return nil, fmt.Errorf("请求体超过上限")
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	for k, v := range in.Headers {
		if strings.EqualFold(k, "host") || strings.EqualFold(k, "content-length") {
			continue
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", "ZError-Web/2.6 (+fnOS)")
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "*/*")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > MaxResponse {
		return nil, fmt.Errorf("响应超过 %d MB 上限", MaxResponse>>20)
	}

	out := &Response{
		Status:  resp.StatusCode,
		Headers: make(map[string]string, len(resp.Header)),
		URL:     resp.Request.URL.String(),
	}
	for k, v := range resp.Header {
		// Hop-by-hop headers would confuse the browser fetch emulation.
		switch strings.ToLower(k) {
		case "connection", "keep-alive", "transfer-encoding", "content-encoding", "content-length":
			continue
		}
		out.Headers[k] = strings.Join(v, ", ")
	}
	if isTextual(resp.Header.Get("Content-Type")) {
		out.Body = string(raw)
		out.Base64 = false
	} else {
		out.Body = encodeBase64(raw)
		out.Base64 = true
	}
	return out, nil
}

func decodeBody(in Request) ([]byte, error) {
	if in.Base64 {
		raw, err := decodeBase64(in.Body)
		if err != nil {
			return nil, fmt.Errorf("请求体不是合法的 base64")
		}
		return raw, nil
	}
	// A UTF-8 body is the common case (JSON APIs); forwarding the bytes as-is
	// keeps byte-for-byte fidelity.
	return []byte(in.Body), nil
}

func checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: 仅支持 http/https", ErrBlocked)
	}
	return checkHost(u)
}

// checkHost rejects private destinations except loopback, which the OCS relay
// and locally hosted models need.
func checkHost(u *url.URL) error {
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: 缺少主机名", ErrBlocked)
	}
	if isLoopbackName(host) {
		return nil
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		// Let the request fail naturally with a network error.
		return nil
	}
	for _, ip := range ips {
		if ip.IsLoopback() {
			continue
		}
		if ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return fmt.Errorf("%w: 内网地址 %s", ErrBlocked, ip)
		}
	}
	return nil
}

func isLoopbackName(host string) bool {
	lower := strings.ToLower(host)
	return lower == "localhost" || lower == "127.0.0.1" || lower == "::1" || lower == "[::1]"
}

func isTextual(contentType string) bool {
	ct := strings.ToLower(contentType)
	if ct == "" {
		return true
	}
	for _, marker := range []string{"json", "text/", "xml", "javascript", "x-www-form-urlencoded", "csv", "html"} {
		if strings.Contains(ct, marker) {
			return true
		}
	}
	return false
}