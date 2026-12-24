package generation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type parallelFixtureTx struct{ pgx.Tx }

func (tx parallelFixtureTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "parallel_admission_fixture."), args...)
}
func (tx parallelFixtureTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.Tx.Exec(ctx, strings.ReplaceAll(sql, "public.", "parallel_admission_fixture."), args...)
}

func TestParallelTextAdmissionPostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GENERATION_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `CREATE SCHEMA parallel_admission_fixture`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := pool.Exec(c, `DROP SCHEMA parallel_admission_fixture CASCADE`); err != nil {
			t.Error(err)
		}
	}()
	for _, sql := range []string{
		`CREATE TABLE parallel_admission_fixture.users(id uuid PRIMARY KEY,status text)`,
		`CREATE TABLE parallel_admission_fixture.api_keys(id uuid PRIMARY KEY,user_id uuid,points_limit numeric)`,
		`CREATE TABLE parallel_admission_fixture.wallets(user_id uuid PRIMARY KEY,available_points numeric)`,
		`INSERT INTO parallel_admission_fixture.users VALUES ('` + testUser + `','active')`,
		`INSERT INTO parallel_admission_fixture.api_keys VALUES ('` + testKey + `','` + testUser + `',NULL)`,
		`INSERT INTO parallel_admission_fixture.wallets VALUES ('` + testUser + `',10)`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	const n = 6
	ready := make(chan error, n)
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tx, err := pool.Begin(ctx)
			if err != nil {
				ready <- err
				return
			}
			defer tx.Rollback(context.Background())
			r := repository{tx: parallelFixtureTx{tx}}
			err = r.lockParallelTextUser(ctx, testUser, string(rune('a'+i)))
			if err == nil {
				err = r.lockUnlimitedKey(ctx, testKey, testUser)
			}
			if err == nil {
				err = r.requireSharedWalletFunds(ctx, testUser, wallet.Amount{})
			}
			ready <- err
			<-release
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-ready; err != nil {
			close(release)
			wg.Wait()
			t.Fatal(err)
		}
	}
	// Duplicate idempotency keys wait; exclusive settlement cannot pass shares.
	for _, tc := range []struct {
		idem      string
		exclusive bool
	}{{"a", false}, {"", true}} {
		tx, err := pool.Begin(ctx)
		if err != nil {
			close(release)
			wg.Wait()
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, `SET LOCAL lock_timeout='100ms'`)
		if err != nil {
			t.Fatal(err)
		}
		r := repository{tx: parallelFixtureTx{tx}}
		if tc.exclusive {
			err = r.lockUser(ctx, testUser)
		} else {
			err = r.lockParallelTextUser(ctx, testUser, tc.idem)
		}
		_ = tx.Rollback(context.Background())
		if err == nil {
			close(release)
			wg.Wait()
			t.Fatal("conflicting lock unexpectedly acquired")
		}
	}
	close(release)
	wg.Wait()
	// Exercise the actual lock sequence with concurrent independent intents
	// and duplicate retries. No upstream requests or wallet mutations occur.
	if _, err := pool.Exec(ctx, `CREATE TABLE parallel_admission_fixture.intents
		(user_id uuid, idem text, PRIMARY KEY(user_id,idem))`); err != nil {
		t.Fatal(err)
	}
	const intents = 1000
	start := time.Now()
	work := make(chan int)
	failures := make(chan error, intents)
	var workers sync.WaitGroup
	for i := 0; i < 20; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for n := range work {
				tx, err := pool.Begin(ctx)
				if err != nil {
					failures <- err
					continue
				}
				r := repository{tx: parallelFixtureTx{tx}}
				idem := fmt.Sprintf("intent-%d", n/2)
				err = r.lockParallelTextUser(ctx, testUser, idem)
				if err == nil {
					err = r.lockUnlimitedKey(ctx, testKey, testUser)
				}
				if err == nil {
					err = r.requireSharedWalletFunds(ctx, testUser, wallet.Amount{})
				}
				if err == nil {
					_, err = tx.Exec(ctx, `INSERT INTO parallel_admission_fixture.intents VALUES ($1,$2)
						ON CONFLICT DO NOTHING`, testUser, idem)
				}
				if err == nil {
					err = tx.Commit(ctx)
				}
				_ = tx.Rollback(context.Background())
				if err != nil {
					failures <- err
				}
			}
		}()
	}
	for i := 0; i < intents; i++ {
		work <- i
	}
	close(work)
	workers.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM parallel_admission_fixture.intents`).Scan(&count); err != nil || count != intents/2 {
		t.Fatalf("unique intents=%d err=%v", count, err)
	}
	t.Logf("%d concurrent admissions including duplicate retries in %s", intents, time.Since(start))
	if _, err := pool.Exec(ctx, `UPDATE parallel_admission_fixture.api_keys SET points_limit=1`); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	r := repository{tx: parallelFixtureTx{tx}}
	if err := r.lockUnlimitedKey(ctx, testKey, testUser); !errors.Is(err, errSerialAdmission) {
		t.Fatalf("limited key must use exclusive path: %v", err)
	}
}
