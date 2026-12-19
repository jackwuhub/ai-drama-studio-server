package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPasswordPolicyAndHash(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
	}{
		{"  unicode 密码 twelve!  ", true},
		{"password123", false},
		{strings.Repeat("界", 128), true},
		{strings.Repeat("界", 129), false},
		{"password1234\n", false},
		{"\xffpassword123456", false},
	} {
		if ValidPassword(tc.value) != tc.valid {
			t.Errorf("unexpected password policy for %q", tc.value)
		}
	}
	hash, err := HashPassword("  unicode 密码 twelve!  ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hash, "unicode") || !VerifyPassword(hash, "  unicode 密码 twelve!  ") || VerifyPassword(hash, "unicode 密码 twelve!") || VerifyPassword("bad$hash", "  unicode 密码 twelve!  ") {
		t.Fatal("hash and password check mismatch")
	}
	second, _ := HashPassword("  unicode 密码 twelve!  ")
	if second == hash {
		t.Fatal("password salts are not unique")
	}
}

func TestAccountAndSessionSignature(t *testing.T) {
	for _, account := range []string{"ab", "username@site", "名字", "with-hyphen", strings.Repeat("x", 33)} {
		if ValidAccount(account) {
			t.Fatalf("accepted account %q", account)
		}
	}
	if !ValidAccount("User_123") {
		t.Fatal("rejected valid account")
	}
	s := &Service{secret: []byte(strings.Repeat("z", 32))}
	token := s.sign(User, "3db02bf1-7d8b-4f64-b897-3e17664b7737", "8ad536dc-c15b-4bb1-bfc4-071b99b9016c", time.Now().Add(time.Minute))
	if !strings.HasPrefix(token, "ses_") {
		t.Fatal("access token namespace missing")
	}
	if token == s.sign(Operator, "3db02bf1-7d8b-4f64-b897-3e17664b7737", "8ad536dc-c15b-4bb1-bfc4-071b99b9016c", time.Now().Add(time.Minute)) {
		t.Fatal("identity domains are not segregated")
	}
}
