package auth

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Real PostgreSQL rejected the previous mixed INSERT/lower($2) parameter
// contexts with SQLSTATE 42P08. Keep explicit types on every shared parameter.
func TestIdentityInsertQueriesDisambiguateRepeatedParameters(t *testing.T) {
	for _, q := range []string{registerUserSQL, createOperatorSQL, bootstrapOperatorSQL} {
		if !strings.Contains(q, "lower($2::varchar)") || !strings.Contains(q, "$1::uuid") || !strings.Contains(q, "$3::text") {
			t.Fatalf("ambiguous identity insert query: %q", q)
		}
	}
}

type authReadQueryMock struct {
	query string
	args  []any
	row   pgx.Row
	err   error
}

func (m *authReadQueryMock) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	m.query, m.args = query, args
	return m.row
}

func (m *authReadQueryMock) Query(_ context.Context, query string, args ...any) (pgx.Rows, error) {
	m.query, m.args = query, args
	return nil, m.err
}

type authReadRow struct{ values []any }

func (r authReadRow) Scan(dst ...any) error {
	if len(dst) != len(r.values) {
		return errors.New("unexpected scan width")
	}
	for j := range dst {
		v := reflect.ValueOf(dst[j])
		if v.Kind() != reflect.Pointer || v.Elem().Type() != reflect.TypeOf(r.values[j]) {
			return errors.New("unexpected scan destination")
		}
		v.Elem().Set(reflect.ValueOf(r.values[j]))
	}
	return nil
}

type authReadErrorRow struct{ err error }

func (r authReadErrorRow) Scan(...any) error { return r.err }

func TestReadRepositoryUsesFixedDomainQueries(t *testing.T) {
	ctx := context.Background()
	created := time.Unix(1720000000, 0)
	for _, tc := range []struct {
		domain                   Domain
		login, session, identity string
	}{
		{User, userLoginSQL, userSessionSQL, userIdentitySQL},
		{Operator, operatorLoginSQL, operatorSessionSQL, operatorIdentitySQL},
	} {
		m := &authReadQueryMock{row: authReadRow{[]any{"id", "Alice", "active", created, "hash"}}}
		r := readRepository{q: m}
		i, hash, err := r.login(ctx, tc.domain, "alice")
		if err != nil || i.ID != "id" || i.Account != "Alice" || i.Status != "active" || !i.CreatedAt.Equal(created) || hash != "hash" || m.query != tc.login || !reflect.DeepEqual(m.args, []any{"alice"}) {
			t.Fatalf("%s login: identity=%+v hash=%q query=%q args=%v err=%v", tc.domain, i, hash, m.query, m.args, err)
		}
		m.row = authReadRow{[]any{true}}
		valid, err := r.activeSession(ctx, tc.domain, "sid", "id")
		if err != nil || !valid || m.query != tc.session || !reflect.DeepEqual(m.args, []any{"sid", "id"}) {
			t.Fatalf("%s session: valid=%v query=%q args=%v err=%v", tc.domain, valid, m.query, m.args, err)
		}
		m.row = authReadRow{[]any{"id", "Alice", "active", created}}
		i, err = r.identity(ctx, tc.domain, "id")
		if err != nil || i.ID != "id" || m.query != tc.identity || !reflect.DeepEqual(m.args, []any{"id"}) {
			t.Fatalf("%s identity: identity=%+v query=%q args=%v err=%v", tc.domain, i, m.query, m.args, err)
		}
	}
	m := &authReadQueryMock{err: pgx.ErrNoRows}
	r := readRepository{q: m}
	if _, err := r.operators(ctx); !errors.Is(err, pgx.ErrNoRows) || m.query != operatorsSQL || len(m.args) != 0 {
		t.Fatalf("operator listing: query=%q args=%v err=%v", m.query, m.args, err)
	}
	for _, query := range []string{userLoginSQL, operatorLoginSQL, userSessionSQL, operatorSessionSQL, userIdentitySQL, operatorIdentitySQL, operatorsSQL} {
		if strings.Contains(query, "%s") || strings.Contains(query, "FOR UPDATE") {
			t.Fatalf("non-constant or locking read SQL: %q", query)
		}
	}
}

func TestReadRepositoryRejectsUnknownDomainsWithoutQuery(t *testing.T) {
	r := readRepository{q: &authReadQueryMock{}}
	ctx := context.Background()
	if _, _, err := r.login(ctx, Domain("users; DROP TABLE operators"), "alice"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("login unknown domain: %v", err)
	}
	if _, err := r.activeSession(ctx, Domain("bad"), "sid", "id"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("session unknown domain: %v", err)
	}
	if _, err := r.identity(ctx, Domain("bad"), "id"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("identity unknown domain: %v", err)
	}
	if m := r.q.(*authReadQueryMock); m.query != "" {
		t.Fatalf("unknown domains executed SQL: %q", m.query)
	}
}

func TestOperatorOperationQueriesScopeActorsBeforePagination(t *testing.T) {
	ctx := context.Background()
	at := time.Unix(1720000000, 0)
	const cursorID = "20000000-0000-4000-8000-000000000000"
	for _, tc := range []struct {
		name, account, scope string
		args                 []any
	}{
		{"operator default", "", "LEFT JOIN operators a ON a.id=e.actor_id WHERE e.actor_type='operator'", []any{&at, cursorID, 21}},
		{"operator account filter", "Staff", "LEFT JOIN operators a ON a.id=e.actor_id WHERE e.actor_type='operator' AND a.account_normalized=lower($4)", []any{&at, cursorID, 21, "Staff"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &authReadQueryMock{err: pgx.ErrNoRows}
			r := readRepository{q: m}
			_, err := r.operatorOperations(ctx, &at, cursorID, 21, tc.account)
			const pagination = ` AND ($1::timestamptz IS NULL OR (e.occurred_at,e.id) < ($1,NULLIF($2,'')::uuid)) ORDER BY e.occurred_at DESC,e.id DESC LIMIT $3`
			if !errors.Is(err, pgx.ErrNoRows) || !strings.HasSuffix(m.query, tc.scope+pagination) || strings.Contains(m.query, "JOIN users") || !reflect.DeepEqual(m.args, tc.args) {
				t.Fatalf("operation scope: query=%q args=%v err=%v", m.query, m.args, err)
			}
		})
	}
}

func TestServiceLoginKeepsDummyAndErrorBoundaryWithReadQueryer(t *testing.T) {
	ctx := context.Background()
	m := &authReadQueryMock{row: authReadErrorRow{pgx.ErrNoRows}}
	s := &Service{readQueryer: m}
	if _, err := s.Login(ctx, User, "alice", "no such password"); !errors.Is(err, ErrUnauthorized) || m.query != userLoginSQL {
		t.Fatalf("missing login: query=%q err=%v", m.query, err)
	}
	m.query = ""
	if _, err := s.Login(ctx, Domain("other"), "alice", "no such password"); !errors.Is(err, ErrUnauthorized) || m.query != "" {
		t.Fatalf("invalid domain: query=%q err=%v", m.query, err)
	}
	for _, login := range []func(context.Context, Domain, string, string) (Tokens, error){s.Login, s.LoginWeb} {
		for _, account := range []string{"ab_1", strings.Repeat("x", 16)} {
			m.query = ""
			if _, err := login(ctx, User, account, "validpass"); !errors.Is(err, ErrUnauthorized) || m.query != userLoginSQL {
				t.Fatalf("valid account format did not reach lookup: query=%q err=%v", m.query, err)
			}
		}
		for _, credentials := range [][2]string{{"abc", "validpass"}, {strings.Repeat("x", 17), "validpass"}, {"alice", "short"}, {"alice", "over sixteen chars"}} {
			m.query = ""
			if _, err := login(ctx, User, credentials[0], credentials[1]); !errors.Is(err, ErrUnauthorized) || m.query != "" {
				t.Fatalf("invalid credentials reached the lookup: query=%q err=%v", m.query, err)
			}
		}
	}
}
