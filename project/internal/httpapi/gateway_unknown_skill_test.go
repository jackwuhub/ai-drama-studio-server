package httpapi

import (
	"encoding/json"
	"testing"
)

func TestUnknownSkillIsIgnoredWithoutAcceptingExtraFields(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		invalid bool
	}{
		{`{"stage":"unknown"}`, false},
		{`{"stage":"script","profile":"unknown"}`, false},
		{`{"stage":"unknown","manual":"unexpected"}`, true},
		{`{"stage":12}`, true},
		{`{"stage":"script","phase":"invalid"}`, true},
	} {
		body := map[string]json.RawMessage{"skill": json.RawMessage(tc.raw)}
		skill, err := takeGatewaySkill(body)
		if (err != nil) != tc.invalid || skill != nil {
			t.Errorf("%s: skill=%v err=%v", tc.raw, skill, err)
		}
		if !tc.invalid && body["skill"] != nil {
			t.Errorf("%s: skill leaked to upstream", tc.raw)
		}
	}
}
