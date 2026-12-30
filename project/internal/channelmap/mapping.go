// Package channelmap translates explicitly configured JSON wire fields.
// Paths are relative to the configured provider origin. Credentials never
// participate in mapping.
package channelmap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var ErrMapping = errors.New("invalid channel mapping")

type Config struct {
	Version    int               `json:"version"`
	Request    map[string]string `json:"request_fields,omitempty"`
	SubmitPath string            `json:"submit_path,omitempty"`
	TaskPath   string            `json:"task_path,omitempty"`
	Submit     map[string]string `json:"submit_fields,omitempty"`
	Task       map[string]string `json:"task_fields,omitempty"`
	Statuses   map[string]string `json:"statuses,omitempty"`
}

var field = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
var path = regexp.MustCompile(`^/[A-Za-z0-9_/-]+(?:/\{id\})?$`)

func (c Config) Validate() error {
	if c.Version != 1 {
		return ErrMapping
	}
	for _, p := range []string{c.SubmitPath, c.TaskPath} {
		if p != "" && (!path.MatchString(p) || strings.Contains(p, "//") || strings.Contains(p, "..")) {
			return ErrMapping
		}
	}
	if strings.Contains(c.SubmitPath, "{id}") || c.TaskPath != "" && !strings.HasSuffix(c.TaskPath, "/{id}") {
		return ErrMapping
	}
	dest := map[string]bool{}
	for from, to := range c.Request {
		if !field.MatchString(from) || !field.MatchString(to) || dest[to] {
			return ErrMapping
		}
		dest[to] = true
	}
	for _, fields := range []map[string]string{c.Submit, c.Task} {
		for name, p := range fields {
			switch name {
			case "id", "task_id", "request_id", "object", "model", "status", "progress", "error", "video_url", "image_url", "image_base64", "choices", "usage", "data", "outputs", "seconds", "duration_seconds", "width", "height", "resolution", "size", "quality", "aspect_ratio":
			default:
				return ErrMapping
			}
			if !strings.HasPrefix(p, "/") || len(p) > 256 || strings.ContainsAny(p, "\r\n\x00") {
				return ErrMapping
			}
			for _, part := range strings.Split(p[1:], "/") {
				if part == "" || strings.Contains(strings.ReplaceAll(strings.ReplaceAll(part, "~1", ""), "~0", ""), "~") {
					return ErrMapping
				}
			}
		}
	}
	for from, to := range c.Statuses {
		if from == "" || len(from) > 80 || (to != "queued" && to != "processing" && to != "succeeded" && to != "failed") {
			return ErrMapping
		}
	}
	return nil
}

type contextKey struct{}

func With(ctx context.Context, c Config) context.Context {
	if c.Validate() != nil {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, c)
}
func From(ctx context.Context) (Config, bool) {
	if ctx == nil {
		return Config{}, false
	}
	c, ok := ctx.Value(contextKey{}).(Config)
	return c, ok
}

// RequestBody renames top-level JSON fields simultaneously.
func (c Config) RequestBody(raw []byte) ([]byte, error) {
	if len(c.Request) == 0 {
		return raw, nil
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || body == nil {
		return nil, ErrMapping
	}
	out := make(map[string]json.RawMessage, len(body))
	for key, value := range body {
		target := key
		if mapped, ok := c.Request[key]; ok {
			target = mapped
		}
		if _, exists := out[target]; exists {
			return nil, ErrMapping
		}
		out[target] = value
	}
	return json.Marshal(out)
}

func (c Config) Route(original string) string {
	// A canonical OpenAI Images path identifies the protocol. Preserve the
	// operation selected by the adapter for generation and editing alike.
	if (original == "/v1/images/generations" || original == "/v1/images/edits") &&
		(c.SubmitPath == "/v1/images/generations" || c.SubmitPath == "/v1/images/edits") {
		return original
	}
	if c.SubmitPath != "" && (original == "/v1/chat/completions" || original == "/v1/images/generations" || original == "/v1/images/edits" || original == "/v1/videos") {
		return c.SubmitPath
	}
	if c.TaskPath != "" && strings.HasPrefix(original, "/v1/videos/") {
		id := strings.TrimPrefix(original, "/v1/videos/")
		if id != "" && !strings.ContainsAny(id, "/\\?#%") {
			return strings.Replace(c.TaskPath, "{id}", url.PathEscape(id), 1)
		}
	}
	return original
}

func pointer(root any, p string) (any, bool) {
	var current = root
	for _, part := range strings.Split(p[1:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch v := current.(type) {
		case map[string]any:
			var ok bool
			current, ok = v[part]
			if !ok {
				return nil, false
			}
		case []any:
			n := 0
			if part == "" {
				return nil, false
			}
			for _, r := range part {
				if r < '0' || r > '9' || n > 100000 {
					return nil, false
				}
				n = n*10 + int(r-'0')
			}
			if n >= len(v) {
				return nil, false
			}
			current = v[n]
		default:
			return nil, false
		}
	}
	return current, true
}

// ResponseBody retains recognized wire fields and overlays available mapped
// canonical fields. Optional fields may be absent in individual responses.
func (c Config) ResponseBody(raw []byte, task bool) ([]byte, error) {
	return c.responseBody(raw, task, nil)
}

// ResponseBodyWithFields also retains explicitly recognized native protocol
// fields. The adapter chooses these, not the mapping or the upstream.
func (c Config) ResponseBodyWithFields(raw []byte, task bool, native ...string) ([]byte, error) {
	return c.responseBody(raw, task, native)
}

func (c Config) responseBody(raw []byte, task bool, native []string) ([]byte, error) {
	fields := c.Submit
	if task {
		fields = c.Task
	}
	if len(fields) == 0 && len(c.Statuses) == 0 {
		return raw, nil
	}
	identity := len(c.Statuses) == 0
	for target, p := range fields {
		identity = identity && p == "/"+target && target != "image_url" && target != "image_base64"
	}
	if identity {
		return raw, nil
	}
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !json.Valid(raw) || dec.Decode(&root) != nil || root == nil {
		return nil, ErrMapping
	}
	out := make(map[string]any, len(root)+len(fields))
	for _, k := range []string{"id", "task_id", "request_id", "object", "model", "status", "progress",
		"video_url", "data", "outputs", "choices", "usage", "error", "seconds", "duration_seconds", "width", "height", "resolution", "size", "quality", "aspect_ratio"} {
		if v, ok := root[k]; ok {
			out[k] = v
		}
	}
	for _, key := range native {
		if v, ok := root[key]; ok {
			out[key] = v
		}
	}
	image := map[string]any{}
	applied := false
	for target, p := range fields {
		v, ok := pointer(root, p)
		if !ok || v == nil {
			continue
		}
		if p == "/"+target && target != "image_url" && target != "image_base64" {
			continue
		}
		applied = true
		switch target {
		case "image_url":
			image["url"] = v
		case "image_base64":
			image["b64_json"] = v
		default:
			out[target] = v
		}
	}
	if len(image) > 0 {
		out["data"] = []any{image}
	}
	if status, ok := out["status"].(string); ok && len(c.Statuses) > 0 {
		if mapped, found := c.Statuses[status]; found {
			out["status"] = mapped
			applied = true
		}
	}
	if native != nil && !applied {
		return raw, nil // optional mapping absent; preserve the native frame
	}
	return json.Marshal(out)
}
