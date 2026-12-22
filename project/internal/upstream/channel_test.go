package upstream

import (
	"strings"
	"testing"
)

func TestDecodeConnections(t *testing.T) {
	const entry = `{"id":"aicost-extra-v1","name":"AICost 第二连接","adapter":"aicost","base_url":"https://www.aicost.me","key_env":"AICOST_SECOND_TOKEN"}`
	items, err := DecodeConnections([]byte("[" + entry + "]"))
	if err != nil || len(items) != 1 || items[0].Scope() != "channel:aicost-extra-v1" {
		t.Fatalf("items=%v err=%v", items, err)
	}
	for _, mode := range []string{"provider_ledger", "response_usage", ""} {
		raw := `[{"id":"aicost-extra-v1","name":"AICost 第二连接","adapter":"aicost","base_url":"https://www.aicost.me","key_env":"AICOST_SECOND_TOKEN","billing_mode":"` + mode + `"}]`
		if _, err := DecodeConnections([]byte(raw)); err != nil {
			t.Fatalf("mode %q rejected: %v", mode, err)
		}
	}
	if _, err := DecodeConnections([]byte("[{\"id\":\"aicost-extra-v1\",\"name\":\"x\",\"adapter\":\"aicost\",\"base_url\":\"https://www.aicost.me\",\"key_env\":\"A\",\"billing_mode\":\"bogus\"}]")); err == nil {
		t.Fatal("accepted unknown billing mode")
	}
	for _, raw := range []string{
		`null`, `[] true`, "[" + entry + "," + entry + "]",
		"[" + strings.Replace(entry, "https://www.aicost.me", "https://other.example", 1) + "]",
		"[" + strings.Replace(entry, `"key_env"`, `"key"`, 1) + "]",
	} {
		if _, err := DecodeConnections([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
