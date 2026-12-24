package contract

import (
	"strings"
	"unicode"
)

// ReservedForwardField identifies platform controls and upstream account
// references. Apply it to protocol envelopes, not opaque user data or schemas.
func ReservedForwardField(name string) bool {
	key := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
	switch key {
	case "authorization", "apikey", "accesstoken", "baseurl", "endpoint", "headers",
		"billing", "billingmode", "price", "cost", "usage", "idempotencykey", "skill",
		"callback", "callbackurl", "webhook", "webhookurl",
		"previousresponseid", "conversation", "fileid", "fileids", "assistantid", "threadid",
		"vectorstoreid", "vectorstoreids", "containerid":
		return true
	default:
		return false
	}
}
