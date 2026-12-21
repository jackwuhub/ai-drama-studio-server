package auth

import "context"

// RecordAPIKeyDisclosure must succeed before an authorized operator receives
// the credential. Only its identifier is recorded, never the secret.
func (s *Service) RecordAPIKeyDisclosure(ctx context.Context, actor Principal, keyID string) error {
	if actor.Domain != Operator || !validUUID(actor.ID) {
		return ErrUnauthorized
	}
	if !validUUID(keyID) {
		return ErrInvalidInput
	}
	return recordOperatorAudit(ctx, s.db, actor.ID, "api_key.admin_revealed", "api_key", keyID)
}
