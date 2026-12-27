package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestGenerationProgressRejectsInvalidEvidence(t *testing.T) {
	for _, raw := range []string{
		``, `null`, `[]`, `{}`, `{"percent":50}`, `{"percent":50,"updated_at":"invalid"}`,
		`{"percent":-1,"updated_at":"2026-12-19T00:00:00Z"}`,
		`{"percent":101,"updated_at":"2026-12-19T00:00:00Z"}`,
		`{"percent":"50","updated_at":"2026-12-19T00:00:00Z"}`,
		`{"stage":"https://private.invalid","updated_at":"2026-12-19T00:00:00Z"}`,
		`{"stage":"generating","updated_at":"0001-01-01T00:00:00Z"}`,
		`{"updated_at":"2026-12-19T00:00:00Z","private":"secret"}`,
	} {
		if p := generationProgress([]byte(raw)); p != nil {
			t.Errorf("accepted invalid progress %s: %+v", raw, p)
		}
	}
	for _, raw := range []string{
		`{"percent":0,"updated_at":"2026-12-19T00:00:00Z"}`,
		`{"percent":100,"updated_at":"2026-12-19T00:00:00Z"}`,
		`{"stage":"queued","updated_at":"2026-12-19T00:00:00Z"}`,
		`{"stage":"fetching_result","updated_at":"2026-12-19T00:00:00Z"}`,
		`{"stage":"caching_result","updated_at":"2026-12-19T00:00:00Z","cache_required":true}`,
	} {
		if p := generationProgress([]byte(raw)); p == nil {
			t.Errorf("lost valid progress %s", raw)
		}
	}
}

func TestGenerationCacheProgressProjection(t *testing.T) {
	p := generationProgress([]byte(`{"stage":"caching_result","updated_at":"2026-12-19T00:00:00Z","percent":60}`))
	if p == nil || !p.CacheRequired || p.Percent == nil || *p.Percent != 60 {
		t.Fatalf("missing measured cache progress: %+v", p)
	}
	retry := generationProgress([]byte(`{"stage":"caching_retry","updated_at":"2026-12-19T00:00:00Z","percent":60}`))
	if retry == nil || !retry.CacheRequired || retry.Percent != nil {
		t.Fatalf("retry must clear the prior attempt's percentage: %+v", retry)
	}
}

func TestUserProgressProductionProjectionsAreClosed(t *testing.T) {
	stamp := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	const id = "00000000-0000-0000-0000-000000000010"
	raw := []byte(`{"percent":62.5,"stage":"generating","updated_at":"2026-12-19T08:00:00+08:00","prompt":"secret","url":"https://private.invalid"}`)
	row := mockReadRow{id, "video_generation", "model", "running", "0", stamp, stamp, false, (*string)(nil), "0", (*string)(nil), "0", "demo-video", "", "pending", (*time.Time)(nil), raw, "pending", "awaiting_evidence"}
	q := &mockQueryer{rows: &mockReadRows{values: []mockReadRow{row}}}
	s := NewWithQueryer(&pgxpool.Pool{}, q)
	list, err := s.UserList(context.Background(), owner, UserFilter{}, "", 10)
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	q.detail = append(mockReadRow{}, row...)
	for range new(detailEvidence).scanTargets() {
		q.detail = append(q.detail, "")
	}
	q.detail[len(q.detail)-2], q.detail[len(q.detail)-1] = []byte("{}"), []byte("{}")
	detail, err := s.UserDetail(context.Background(), owner, id)
	if err != nil {
		t.Fatal(err)
	}
	q.detail = row
	keyDetail, err := s.KeyDetail(context.Background(), owner, "00000000-0000-0000-0000-000000000099", id)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []Generation{list.Items[0], detail, keyDetail} {
		if job.Progress == nil || job.Progress.Percent == nil || *job.Progress.Percent != 62.5 || job.Progress.Stage != "generating" || !job.Progress.UpdatedAt.Equal(stamp) {
			t.Fatalf("missing observed progress: %+v", job.Progress)
		}
		body, err := json.Marshal(job.Progress)
		if err != nil || string(body) != `{"percent":62.5,"stage":"generating","updated_at":"2026-12-19T00:00:00Z"}` {
			t.Fatalf("unsafe or incorrect projection: %s %v", body, err)
		}
	}
	for _, sql := range []string{userListSQL, userKeyListSQL, userDetailSQL, keyDetailSQL} {
		if !strings.Contains(sql, "to_jsonb(j)->'progress'") {
			t.Fatal("progress projection requires migration-compatible JSON lookup")
		}
	}
}
