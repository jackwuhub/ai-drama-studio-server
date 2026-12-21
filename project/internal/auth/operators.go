package auth

import (
	"context"
	"errors"
)

var (
	ErrOperatorNotFound = errors.New("operator not found")
	ErrSelfDisable      = errors.New("cannot disable own operator account")
)

func (s *Service) DisableOperator(ctx context.Context, actor Principal, targetID string) error {
	if actor.Domain != Operator || !validUUID(actor.ID) {
		return ErrUnauthorized
	}
	if !validUUID(targetID) {
		return ErrInvalidInput
	}
	if actor.ID == targetID {
		return ErrSelfDisable
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Lock both identities in the same order so simultaneous disable requests
	// cannot both proceed after either actor's account loses access.
	statuses, err := lockOperatorStatuses(ctx, tx, actor.ID, targetID)
	if err != nil {
		return err
	}
	if statuses[actor.ID] != "active" {
		return ErrUnauthorized
	}
	switch statuses[targetID] {
	case "":
		return ErrOperatorNotFound
	case "disabled":
		return nil
	}
	w := writeRepository{q: tx}
	if err := w.disableOperator(ctx, targetID); err != nil {
		return err
	}
	if err := w.passwordRevoke(ctx, Operator, targetID); err != nil {
		return err
	}
	if err := recordOperatorAudit(ctx, tx, actor.ID, "operator.disabled", "operator", targetID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
