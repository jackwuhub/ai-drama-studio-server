package apikey

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func NewWithRecovery(pool *pgxpool.Pool, master string) (*Service, error) {
	key, err := base64.StdEncoding.Strict().DecodeString(master)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid API key recovery configuration")
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte("ai-drama-studio/api-key-recovery/v1"))
	block, err := aes.NewCipher(h.Sum(nil))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Service{db: pool, recovery: aead}, nil
}

func recoveryBinding(owner, id string) []byte { return []byte(strings.ToLower(owner + ":" + id)) }

func (s *Service) sealSecret(owner, id, secret string) ([]byte, error) {
	nonce := make([]byte, s.recovery.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.recovery.Seal(nonce, nonce, []byte(secret), recoveryBinding(owner, id)), nil
}

func (s *Service) Reveal(ctx context.Context, owner, id string) (string, error) {
	if s == nil || s.db == nil || s.recovery == nil || !validUUID(owner) || !validUUID(id) {
		return "", ErrNotFound
	}
	data, err := (readRepository{q: s.db}).recoverableSecret(ctx, owner, id)
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "42703") {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return s.openSecret(owner, id, data)
}

func (s *Service) openSecret(owner, id string, data []byte) (string, error) {
	n := s.recovery.NonceSize()
	if len(data) < n+s.recovery.Overhead() {
		return "", ErrNotFound
	}
	plain, err := s.recovery.Open(nil, data[:n], data[n:], recoveryBinding(owner, id))
	if err != nil || !validSecret(string(plain)) {
		return "", errors.New("unable to decrypt API key")
	}
	return string(plain), nil
}
