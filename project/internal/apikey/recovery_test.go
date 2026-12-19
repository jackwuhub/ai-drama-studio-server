package apikey

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestRecoveryAuthenticatesOwnerAndCredential(t *testing.T) {
	master := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32))
	s, err := NewWithRecovery(nil, master)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := newSecret()
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.sealSecret("owner", "key", secret)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.sealSecret("owner", "key", secret)
	if err != nil || bytes.Equal(a, b) || bytes.Contains(a, []byte(secret)) {
		t.Fatal("unsafe ciphertext")
	}
	restarted, _ := NewWithRecovery(nil, master)
	if got, err := restarted.openSecret("owner", "key", a); err != nil || got != secret {
		t.Fatal("could not recover after restart")
	}
	if _, err := s.openSecret("different", "key", a); err == nil {
		t.Fatal("owner binding not enforced")
	}
	if _, err := s.openSecret("owner", "different", a); err == nil {
		t.Fatal("credential binding not enforced")
	}
}
