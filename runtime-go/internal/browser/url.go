package browser

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrBadRequest marks caller mistakes (unknown browser id, bad args).
var ErrBadRequest = errors.New("请求参数有误")

// normalizeURL accepts bare hosts and rejects non-http(s) schemes so the
// headless browser cannot be pointed at file:// or chrome:// endpoints.
func normalizeURL(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", fmt.Errorf("%w: 网址不能为空", ErrBadRequest)
	}
	lower := strings.ToLower(text)
	for _, scheme := range []string{"javascript:", "file:", "chrome:", "chrome-extension:", "data:", "about:"} {
		if strings.HasPrefix(lower, scheme) {
			// about:blank is the only allowed non-http target.
			if lower == "about:blank" {
				return "about:blank", nil
			}
			return "", fmt.Errorf("%w: 不支持 %s 协议", ErrBadRequest, strings.TrimSuffix(scheme, ":"))
		}
	}
	if !strings.Contains(lower, "://") {
		text = "https://" + text
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return "", fmt.Errorf("%w: 网址无法解析: %v", ErrBadRequest, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("%w: 只支持 http/https", ErrBadRequest)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("%w: 网址缺少主机名", ErrBadRequest)
	}
	return parsed.String(), nil
}