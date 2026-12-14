package config

import "testing"

func TestLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		addr    string
		want    string
		wantErr bool
	}{
		{"default", "", "127.0.0.1:8080", false},
		{"configured", "127.0.0.1:9000", "127.0.0.1:9000", false},
		{"ipv6", "[::1]:9000", "[::1]:9000", false},
		{"no port", "localhost", "", true},
		{"zero port", "127.0.0.1:0", "", true},
		{"large port", "127.0.0.1:65536", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := Load(func(key string) string {
				if key == "HTTP_ADDR" {
					return tc.addr
				}
				return ""
			})
			if (err != nil) != tc.wantErr || cfg.HTTPAddr != tc.want {
				t.Fatalf("Load = (%q, %v), want (%q, error=%v)", cfg.HTTPAddr, err, tc.want, tc.wantErr)
			}
		})
	}
}
