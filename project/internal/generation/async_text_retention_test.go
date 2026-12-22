package generation

import (
	"context"
	"errors"
	"testing"
)

type retentionFixture struct {
	queue, results int
	fail           error
}

func (s *retentionFixture) Expire(_ context.Context, limit int) (int64, error) {
	s.queue = limit
	return 0, s.fail
}
func (s *retentionFixture) ExpireResults(_ context.Context, limit int) (int64, error) {
	s.results = limit
	return 0, nil
}

func TestAsyncRetentionSweepsBodiesEvenWhenQueueSweepFails(t *testing.T) {
	fixture := retentionFixture{fail: errors.New("fixture queue failure")}
	err := maintainAsyncTextRetention(t.Context(), &fixture)
	if !errors.Is(err, fixture.fail) || fixture.queue != 200 || fixture.results != 200 {
		t.Fatalf("independent bounded retention required: %+v err=%v", fixture, err)
	}
}
