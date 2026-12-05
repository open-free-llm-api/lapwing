package server

import (
	"net/http"
	"strings"
)

// normalizeProxyPath collapses duplicated /v1 prefixes (such as /v1/v1/messages)
// while leaving distinct segment names like /v1/v1beta untouched.
func normalizeProxyPath(p string) string {
	for strings.HasPrefix(p, "/v1/v1") {
		rest := p[len("/v1"):]
		if rest == "/v1" || strings.HasPrefix(rest, "/v1/") {
			p = rest
		} else {
			break
		}
	}
	switch p {
	case "/v1/chat/completions/", "/chat/completions/",
		"/v1/responses/", "/responses/",
		"/v1/messages/", "/messages/",
		"/v1/messages/count_tokens/", "/messages/count_tokens/":
		p = strings.TrimSuffix(p, "/")
	}
	return p
}

func rewriteRequestPath(r *http.Request) {
	if r == nil || r.URL == nil {
		return
	}
	if normalized := normalizeProxyPath(r.URL.Path); normalized != r.URL.Path {
		r.URL.Path = normalized
		r.URL.RawPath = ""
	}
}
