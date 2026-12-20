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
		{"  unicode 密码  ", true},
		{"12345", false},
		{"123456", true},
		{strings.Repeat("界", 16), true},
		{strings.Repeat("😀", 16), true},
		{strings.Repeat("界", 17), false},
		{"password1234\n", false},
		{"\xffpassword123456", false},
	} {
		if ValidPassword(tc.value) != tc.valid {
			t.Errorf("unexpected password policy for %q", tc.value)
		}
	}
	hash, err := HashPassword("  unicode 密码  ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hash, "unicode") || !VerifyPassword(hash, "  unicode 密码  ") || VerifyPassword(hash, "unicode 密码") || VerifyPassword("bad$hash", "  unicode 密码  ") {
		t.Fatal("hash and password check mismatch")
	}
	second, _ := HashPassword("  unicode 密码  ")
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

func TestAccountLengthBoundaries(t *testing.T) {
	for _, account := range []string{"Abc", "Ab_1", "Abcd1", strings.Repeat("x", 17), "name12\n", "名字abcd"} {
		if ValidAccount(account) {
			t.Fatalf("accepted out-of-range account %q", account)
		}
	}
	for _, account := range []string{"Ab_c12", "LongAccount123", strings.Repeat("x", 16)} {
		if !ValidAccount(account) {
			t.Fatalf("rejected valid new account %q", account)
		}
	}
	for _, account := range []string{"Ab_1", "Abcd1", strings.Repeat("x", 16)} {
		if !ValidExistingAccount(account) {
			t.Fatalf("rejected existing account %q", account)
		}
	}
	for _, account := range []string{"Abc", strings.Repeat("x", 17), "name12\n", "名字abcd"} {
		if ValidExistingAccount(account) {
			t.Fatalf("accepted malformed existing account %q", account)
		}
	}
}
