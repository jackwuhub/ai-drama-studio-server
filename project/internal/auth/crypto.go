package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

var accountPattern = regexp.MustCompile(`^[A-Za-z0-9_]{4,16}$`)
var ErrInvalidInput = errors.New("invalid identity input")

// ValidAccount validates a newly chosen account name.
func ValidAccount(account string) bool { return len(account) >= 6 && ValidExistingAccount(account) }

// ValidExistingAccount also accepts existing 4–5 character account names for lookup.
func ValidExistingAccount(account string) bool { return accountPattern.MatchString(account) }

func ValidPassword(password string) bool {
	if len(password) > 64 || !utf8.ValidString(password) {
		return false
	}
	if count := utf8.RuneCountInString(password); count < 6 || count > 16 {
		return false
	}
	for _, r := range password {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func HashPassword(password string) (string, error) {
	if !ValidPassword(password) {
		return "", ErrInvalidInput
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	derived := argon2.IDKey([]byte(password), salt, 2, 64*1024, 1, 32)
	return fmt.Sprintf("argon2id$v=19$m=65536,t=2,p=1$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(derived)), nil
}

func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "argon2id" || parts[1] != "v=19" || parts[2] != "m=65536,t=2,p=1" || len(password) > 1024 {
		return false
	}
	salt, e1 := base64.RawStdEncoding.DecodeString(parts[3])
	expected, e2 := base64.RawStdEncoding.DecodeString(parts[4])
	if e1 != nil || e2 != nil || len(salt) != 16 || len(expected) != 32 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, 2, 64*1024, 1, 32)
	return subtle.ConstantTimeCompare(got, expected) == 1
}

func newUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	s := hex.EncodeToString(b)
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], nil
}

func randomToken() (string, [32]byte, error) {
	var digest [32]byte
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", digest, err
	}
	value := base64.RawURLEncoding.EncodeToString(b)
	digest = sha256.Sum256([]byte(value))
	return value, digest, nil
}

func mac(key []byte, message string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(message))
	return h.Sum(nil)
}
