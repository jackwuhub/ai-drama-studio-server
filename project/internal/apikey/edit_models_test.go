package apikey

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeModelSelection(t *testing.T) {
	id := "aaaaaaaa-0000-4000-8000-000000000001"
	got, err := normalizeModelSelection([]string{strings.ToUpper(id)})
	if err != nil || len(got) != 1 || got[0] != id {
		t.Fatalf("failed to normalize selection: %v %v", got, err)
	}
	if empty, err := normalizeModelSelection([]string{}); err != nil || empty == nil || modelAccessMode(empty) != ModelAccessAll {
		t.Fatalf("explicit empty selection must be accepted: %#v %v", empty, err)
	}
	for _, entries := range [][]string{{"invalid"}, {id, strings.ToUpper(id)}, make([]string, 101)} {
		if _, err := normalizeModelSelection(entries); !errors.Is(err, ErrInvalid) {
			t.Fatalf("bad selection accepted: %v", err)
		}
	}
}
