package textstream

import "testing"

func TestTerminalChatFailureDoesNotExposeProviderContent(t *testing.T) {
	for _, tc := range []struct{ frame, code string }{
		{"event: error\ndata: {\"error\":{\"code\":\"content_policy_violation\",\"message\":\"private\"}}\n\n", "content_policy_violation"},
		{"data: {\"error\":{\"code\":\"server_error\"}}\n\n", ""},
		{"data: {\"error\":{\"code\":\"custom private\"}}\n\n", ""},
		{"data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n", ""},
	} {
		if got := terminalChatError([]byte(tc.frame)); got != tc.code {
			t.Fatalf("code=%q want %q", got, tc.code)
		}
	}
}
