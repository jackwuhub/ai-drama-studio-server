package modelicon

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

var publicIconToken = regexp.MustCompile(`(?i)^(openai|claude|deepseek|gemini|glm|zhipu|moonshot|kimi|grok|xai|kling|minimax|jimeng|volcengine|midjourney|wan|magi)(\.color)?$`)

// Public permits known asset tokens and image URLs on AiCost's public origin only.
// Never reflect a signed URL, arbitrary upstream metadata or third-party URL.
func Public(raw string) string {
	s := strings.TrimSpace(raw)
	if publicIconToken.MatchString(s) {
		return s
	}
	if !strings.HasPrefix(s, "https://") && (!strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//")) {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || len(s) > 512 || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || strings.ContainsAny(s, "\\\r\n") ||
		(u.IsAbs() && (u.Scheme != "https" || u.Host != "www.aicost.me")) || (!u.IsAbs() && u.Host != "") {
		return ""
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".svg", ".png", ".webp", ".jpg", ".jpeg", ".ico":
		return s
	}
	return ""
}
