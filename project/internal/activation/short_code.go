package activation

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
const shortCodeSize = 10
const previousShortCodeSize = 6

type codeKeys struct {
	lookup [32]byte
	aead   cipher.AEAD
}

// NewWithSecret enables short-code issuance and operator inventory recovery.
// The independent configuration secret must contain 32 random bytes, base64 encoded.
func NewWithSecret(pool activationDB, secret string) (*Service, error) {
	master, err := base64.StdEncoding.Strict().DecodeString(secret)
	if err != nil || len(master) != 32 || base64.StdEncoding.EncodeToString(master) != secret {
		return nil, errors.New("APP_ACTIVATION_CODE_SECRET must be 32 random bytes encoded using standard base64")
	}
	lookup := keyedDigest(master, "activation-code/lookup-key/v1")
	encryption := keyedDigest(master, "activation-code/encryption-key/v1")
	block, err := aes.NewCipher(encryption[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Service{db: pool, keys: &codeKeys{lookup, aead}}, nil
}

func keyedDigest(key []byte, value string) (out [32]byte) {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	mac.Sum(out[:0])
	return
}

func generateShortCode() (string, error) {
	var code [shortCodeSize]byte
	var entropy [16]byte
	for i := 0; i < len(code); {
		if _, err := rand.Read(entropy[:]); err != nil {
			return "", err
		}
		for _, value := range entropy {
			// Ignore the tail to avoid modulo bias.
			if int(value) >= 256/len(alphabet)*len(alphabet) {
				continue
			}
			code[i] = alphabet[int(value)%len(alphabet)]
			i++
			if i == len(code) {
				break
			}
		}
	}
	return string(code[:]), nil
}

func validShortCodeSize(size int) bool {
	return size == shortCodeSize || size == previousShortCodeSize
}

func canonicalShortCode(plain string) (string, bool) {
	if !validShortCodeSize(len(plain)) {
		return "", false
	}
	var canonical [shortCodeSize]byte
	for i := 0; i < len(plain); i++ {
		b := plain[i]
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		if !(b >= 'A' && b <= 'Z' || b >= '0' && b <= '9') {
			return "", false
		}
		canonical[i] = b
	}
	return string(canonical[:len(plain)]), true
}

func (s *Service) codeDigest(plain string) ([32]byte, error) {
	if short, ok := canonicalShortCode(plain); ok && s.keys != nil {
		return keyedDigest(s.keys.lookup[:], short), nil
	}
	if validateLegacyCode(plain) {
		return sha256.Sum256([]byte(plain)), nil
	}
	return [32]byte{}, ErrUnavailable
}

func (k *codeKeys) seal(id, code string) ([]byte, error) {
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return k.aead.Seal(nonce, nonce, []byte(code), []byte(id)), nil
}

func (k *codeKeys) open(id string, ciphertext []byte) (string, error) {
	if k == nil || !validShortCodeSize(len(ciphertext)-k.aead.NonceSize()-k.aead.Overhead()) {
		return "", errors.New("activation code ciphertext unavailable")
	}
	n := k.aead.NonceSize()
	plain, err := k.aead.Open(nil, ciphertext[:n], ciphertext[n:], []byte(id))
	if err != nil {
		return "", errors.New("activation code ciphertext cannot be authenticated")
	}
	code, ok := canonicalShortCode(string(plain))
	if !ok || code != string(plain) {
		return "", errors.New("activation code ciphertext contains an invalid code")
	}
	return code, nil
}
