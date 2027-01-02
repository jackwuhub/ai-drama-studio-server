package modelicon

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

var publicIconToken = regexp.MustCompile(`(?i)^(openai|claude|deepseek|gemini|glm|zhipu|moonshot|kimi|grok|xai|kling|minimax|hailuo|jimeng|volcengine|midjourney|wan|magi|meta|pixverse|qwen|hunyuan|seedance|seedream|dreamina|suno)(\.color)?$`)

var brandIcons = []struct {
	pattern *regexp.Regexp
	icon    string
}{
	{regexp.MustCompile(`^suno([-.]|$)`), "suno"},
	{regexp.MustCompile(`^(gpt-image-mj|midjourney)([-.\s]|$)`), "midjourney"},
	{regexp.MustCompile(`^(gpt([-.]|[0-9])|openai[-.]|o[134]([-.]|$))`), "openai"},
	{regexp.MustCompile(`^(claude|anthropic)([-.]|$)`), "claude"},
	{regexp.MustCompile(`^deepseek([-.]|$)`), "deepseek"},
	{regexp.MustCompile(`^(gemini|nano-banana)([-.]|$)`), "gemini"},
	{regexp.MustCompile(`^(glm|zhipu)([-.]|$)`), "zhipu"},
	{regexp.MustCompile(`^(kimi|moonshot)([-.]|$)`), "moonshot"},
	{regexp.MustCompile(`^grok([-.]|$)`), "grok"},
	{regexp.MustCompile(`^kling([-.]|$)`), "kling"},
	{regexp.MustCompile(`^h3(-video([-.]|$)|满血版$)|^minimax-h3([-.]|$)|^hailuo([-.]|$)`), "hailuo"},
	{regexp.MustCompile(`^(minimax|hailuo)([-.]|$)`), "minimax"},
	{regexp.MustCompile(`^((seedance|seedream)([-._]|[0-9]|$)|jimeng([-.]|$))`), "jimeng"},
	{regexp.MustCompile(`^(wan([-.]|[0-9])|vt-happywan([-.]|$)|happywan-(pro|seconds)$)`), "wan"},
	{regexp.MustCompile(`^(kl-)?magi([-.]|$)`), "magi"},
	{regexp.MustCompile(`^(火山|volcengine([-.]|$))`), "volcengine"},
	{regexp.MustCompile(`^muse[-\s]video[-\s]2(\.0)?($|[-\s])`), "meta"},
	{regexp.MustCompile(`^pixverse([-.]|$)`), "pixverse"},
	{regexp.MustCompile(`^qwen([-.]|[0-9]|$)`), "qwen"},
	{regexp.MustCompile(`^(hunyuan|hy4flash)([-.]|$)`), "hunyuan"},
	{regexp.MustCompile(`^((achernar|denebola)-)?(seedance|seedream)([-._]|[0-9]|$)`), "jimeng"},
	{regexp.MustCompile(`^sd2\.0(-fast满血|满血稳定版)$`), "jimeng"},
}

// ForModel uses the private identifier only to select a known public asset.
// It never returns the identifier or builds an asset URL from it.
func ForModel(raw, upstreamModel string) string {
	if icon := Public(raw); icon != "" {
		return icon
	}
	model := strings.ToLower(strings.TrimSpace(upstreamModel))
	for _, brand := range brandIcons {
		if brand.pattern.MatchString(model) {
			return brand.icon
		}
	}
	return "" // UI keeps its existing generic fallback.
}

// Public permits known asset tokens and image URLs on AiCost's public origin only.
// Never reflect a signed URL, arbitrary upstream metadata or third-party URL.
func Public(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) > 512 {
		return ""
	}
	if publicIconToken.MatchString(s) {
		return s
	}
	if !strings.HasPrefix(s, "https://") && (!strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//")) {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || strings.ContainsAny(s, "\\\r\n") ||
		(u.IsAbs() && (u.Scheme != "https" || u.Host != "www.aicost.me")) || (!u.IsAbs() && u.Host != "") {
		return ""
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".svg", ".png", ".webp", ".jpg", ".jpeg", ".ico":
		return s
	}
	return ""
}
