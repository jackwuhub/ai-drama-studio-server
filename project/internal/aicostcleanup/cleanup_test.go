package aicostcleanup

import (
	"errors"
	"testing"
)

func validRequest() Request {
	return Request{SocketDir: "/tmp/local-pg", Database: "aicost_cleanup_test_fixture", Role: "isolated", Port: 59742, Channels: []string{"primary-token"}}
}

func TestValidateRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		modify func(*Request)
		want   error
	}{
		{"explicit legacy scopes", func(r *Request) {
			r.Channels = []string{"primary-token", "aicost-exit:*", "aicost-exit:text:fixture", "channel:old-aicost"}
		}, nil},
		{"must opt in", func(r *Request) { r.Channels = nil }, ErrScope},
		{"known other provider", func(r *Request) { r.Channels = []string{"channel:Xiaoxiao"} }, ErrScope},
		{"no general wildcard", func(r *Request) { r.Channels = []string{"channel:*"} }, ErrScope},
		{"no production target", func(r *Request) { r.Database = "app_prod" }, ErrNotTestDatabase},
		{"no remote", func(r *Request) { r.SocketDir = "127.0.0.1" }, ErrNotTestDatabase},
		{"no fallback endpoints", func(r *Request) { r.SocketDir = "/tmp/local-pg,example.com" }, ErrNotTestDatabase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := validRequest()
			tc.modify(&r)
			if err := r.validate(); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
