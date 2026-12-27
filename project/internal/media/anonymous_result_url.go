package media

import (
	"net/url"
	"path"
	"strings"
)

// ValidAnonymousResultURL validates a link for direct delivery to the owner.
// It does not resolve DNS, follow a redirect, or prove that a CDN serves the
// asset anonymously. A signed CDN URL is an asset capability, not a bearer
// credential for the generation API. Never use this validation to fetch bytes.
func ValidAnonymousResultURL(raw string) bool {
	if !strings.HasPrefix(raw, "https://") || ValidateResultURL(raw) != nil || strings.ContainsAny(raw, " #") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !safeResultURLComponent(u.Path) || !safeResultURLComponent(u.RawQuery) {
		return false
	}
	if u.Host == "aicost.me" || u.Host == "www.aicost.me" {
		// The fixed provider API requires our server bearer; never publish its
		// generation, task content, or account routes as downloadable assets.
		p := strings.ToLower(path.Clean(u.Path))
		for _, prefix := range []string{"/api", "/v1", "/v1beta", "/v2"} {
			if p == prefix || strings.HasPrefix(p, prefix+"/") {
				return false
			}
		}
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for key, values := range query {
		if !safeResultURLComponent(key) {
			return false
		}
		switch strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(key), "-", ""), "_", "") {
		case "authorization", "apikey", "xapikey", "accesstoken", "authtoken", "bearer", "password":
			return false
		}
		for _, value := range values {
			if !safeResultURLComponent(value) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(value)), "bearer ") {
				return false
			}
		}
	}
	return true
}

func safeResultURLComponent(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return false
		}
	}
	return true
}
