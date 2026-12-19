package database

import (
	"crypto/tls"
	"testing"
)

func TestTLSConfig(t *testing.T) {
	tests := []struct {
		mode         string
		wantNil      bool
		wantInsecure bool
	}{
		{"disable", true, false},
		{"require", false, true},
		{"verify-ca", false, false},
		{"verify-full", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.mode, func(t *testing.T) {
			got, err := newTLSConfig(&tls.Config{ServerName: "db.example"}, tc.mode, "")
			if err != nil {
				t.Fatal(err)
			}
			if (got == nil) != tc.wantNil {
				t.Fatalf("TLS config nil = %v, want %v", got == nil, tc.wantNil)
			}
			if got != nil {
				if got.InsecureSkipVerify != tc.wantInsecure {
					t.Fatalf("InsecureSkipVerify = %v", got.InsecureSkipVerify)
				}
				if got.ServerName != "db.example" || got.MinVersion != tls.VersionTLS12 {
					t.Fatalf("TLS settings not preserved: %+v", got)
				}
			}
		})
	}
}
