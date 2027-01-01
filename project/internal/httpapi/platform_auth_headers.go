package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"ai-drama-studio-server/internal/apikey"
)

// Accept matching credentials in both headers for SDK compatibility. Reject
// conflicting or repeated headers before looking up an account.
func platformRequestSecret(header http.Header, allowAPIKey bool) (string, bool) {
	auth := header.Values("Authorization")
	keys := header.Values("X-Api-Key")
	if len(auth) > 1 || len(keys) > 1 {
		return "", false
	}
	if len(auth) == 0 {
		if allowAPIKey && len(keys) == 1 && apikey.ValidSecret(keys[0]) {
			return keys[0], true
		}
		return "", false
	}
	scheme, secret, ok := strings.Cut(auth[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || !apikey.ValidSecret(secret) {
		return "", false
	}
	if len(keys) == 1 && subtle.ConstantTimeCompare([]byte(secret), []byte(keys[0])) != 1 {
		return "", false
	}
	return secret, true
}
