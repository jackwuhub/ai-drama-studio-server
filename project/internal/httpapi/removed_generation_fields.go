package httpapi

import (
	"encoding/json"
	"errors"
	"strings"
)

// Reject removed platform metadata before forwarding native requests upstream.
func rejectRemovedGenerationFields(body map[string]json.RawMessage) error {
	for key := range body {
		if strings.EqualFold(key, "skill") || strings.EqualFold(key, "context_attributes") || strings.EqualFold(key, "validation_skill_id") {
			return errors.New("Skill and creative context fields are no longer supported. Send the prompt directly.")
		}
	}
	return nil
}
