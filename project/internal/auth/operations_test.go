package auth

import (
	"context"
	"errors"
	"testing"
)

func TestOperatorOperationsRejectsOtherDomains(t *testing.T) {
	s := &Service{}
	for _, domain := range []Domain{User, "system"} {
		p := Principal{Domain: domain, ID: "10000000-0000-4000-8000-000000000000"}
		if _, err := s.OperatorOperations(context.Background(), p, "", 20, ""); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("%s operation query: %v", domain, err)
		}
	}
}
