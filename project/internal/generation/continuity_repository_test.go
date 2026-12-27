package generation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Requires a disposable PostgreSQL database with migration 137 applied.
func TestContinuityRepositoryPostgres(t *testing.T) {
	dsn := os.Getenv("SKILL_CONTINUITY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL not configured")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := Service{DB: pool}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(random)
	fingerprint := strings.Repeat("a", 64)
	var wg sync.WaitGroup
	var mu sync.Mutex
	owners := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			owner, _, err := s.claimContinuity(context.Background(), key, fingerprint)
			if err != nil && !errors.Is(err, ErrServiceUnavailable) {
				t.Errorf("claim: %v", err)
			}
			if owner {
				mu.Lock()
				owners++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if owners != 1 {
		t.Fatalf("owners=%d", owners)
	}
	if _, _, err := s.claimContinuity(t.Context(), key, strings.Repeat("b", 64)); !errors.Is(err, ErrStoreConflict) {
		t.Fatalf("conflict: %v", err)
	}
	if err := s.finishContinuity(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	owner, matched, err := s.claimContinuity(t.Context(), key, fingerprint)
	if err != nil || owner || !matched {
		t.Fatalf("replay: %v %v %v", owner, matched, err)
	}
}
