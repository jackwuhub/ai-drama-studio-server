package skills

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

const validationPromptSQL = `SELECT r.markdown_content FROM public.skills s
 JOIN public.skill_revisions r ON r.skill_id=s.id AND r.revision_no=s.current_revision
 WHERE s.id=$1::uuid AND s.status='published' AND ` + applicableOfferingSQL + `
 AND jsonb_typeof(s.applicable_capabilities)='array' AND s.applicable_capabilities ? $3
 FOR SHARE OF s`

// ValidationPromptTx reads an explicitly selected, private Skill for the
// offering actually admitted to a validation job. Callers must pass the
// admission transaction and must not expose the Markdown in a response.
func ValidationPromptTx(ctx context.Context, tx SnapshotTx, id, offeringID, capability string) (string, error) {
	if tx == nil || !snapshotUUID.MatchString(id) || !snapshotUUID.MatchString(offeringID) || !validCapability(capability) {
		return "", ErrInvalid
	}
	var prompt string
	err := tx.QueryRow(ctx, validationPromptSQL, id, strings.ToLower(offeringID), capability).Scan(&prompt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrMissing
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(prompt) == "" {
		return "", ErrMissing
	}
	return prompt, nil
}
