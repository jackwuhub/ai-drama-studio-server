package httpapi

import (
	"encoding/json"
	"testing"
)

func TestKeyModelSelectionJSON(t *testing.T) {
	for _, tc := range []struct {
		body    string
		wantNil bool
		wantLen int
		invalid bool
	}{
		{body: `{"points_limit":"2"}`, wantNil: true},
		{body: `{"allowed_offering_ids":[]}`},
		{body: `{"allowed_offering_ids":["id"]}`, wantLen: 1},
		{body: `{"allowed_offering_ids":null}`, invalid: true},
		{body: `{"allowed_offering_ids":[null]}`, invalid: true},
		{body: `{"allowed_offering_ids":"id"}`, invalid: true},
	} {
		var input struct {
			IDs keyModelSelection `json:"allowed_offering_ids"`
		}
		err := json.Unmarshal([]byte(tc.body), &input)
		if (err != nil) != tc.invalid || !tc.invalid && ((input.IDs == nil) != tc.wantNil || len(input.IDs) != tc.wantLen) {
			t.Errorf("%s: ids=%#v err=%v", tc.body, input.IDs, err)
		}
	}
}
