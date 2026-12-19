package tempassets

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"
)

func TestOptionalHostingEnvironmentIsCompleteAndStable(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	s, err := FromEnv(get)
	if s != nil || err != nil {
		t.Fatal("empty config must disable hosting")
	}
	env["APP_TEMP_ASSET_DIR"] = filepath.Join(t.TempDir(), "inputs")
	if _, err = FromEnv(get); err == nil {
		t.Fatal("partial config accepted")
	}
	env["APP_TEMP_ASSET_ORIGIN"] = "https://assets.example.com"
	env["APP_TEMP_ASSET_SECRET"] = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("s", 32)))
	s, err = FromEnv(get)
	if err != nil || s == nil {
		t.Fatal(err)
	}
	env["APP_TEMP_ASSET_TTL_SECONDS"] = "-1"
	if _, err = FromEnv(get); err == nil {
		t.Fatal("invalid TTL accepted")
	}
}
