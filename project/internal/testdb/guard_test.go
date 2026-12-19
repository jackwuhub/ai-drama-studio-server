package testdb

import (
	"errors"
	"testing"
)

func TestValidate(t *testing.T) {
	for _, raw := range []string{"postgres://tester:pass@localhost:5432/ai_drama_test_auth?application_name=ai_drama_disposable_test", "postgresql://tester:pass@127.0.0.1:5432/ai_drama_test_suite?application_name=ai_drama_disposable_test"} {
		if err := Validate(raw); err != nil {
			t.Fatalf("local disposable database rejected: %v", err)
		}
	}
	for _, raw := range []string{"", "postgres://super:secret@rds.example/manju", "postgres://tester:pass@localhost/manju", "postgres://tester:pass@192.0.2.10/ai_drama_test_auth", "postgres://tester:pass@localhost/ai_drama_test_auth?host=remote.example", "postgres://tester:pass@localhost/ai_drama_test_auth?hostaddr=192.0.2.10"} {
		err := Validate(raw)
		if !errors.Is(err, ErrUnsafe) || err.Error() != ErrUnsafe.Error() {
			t.Fatalf("unsafe URL not safely rejected: %v", err)
		}
	}
}
