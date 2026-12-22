package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type emptyJobRows struct{ pgx.Rows }

func (emptyJobRows) Next() bool { return false }
func (emptyJobRows) Err() error { return nil }
func (emptyJobRows) Close()     {}

type emptyJobReader struct {
	jobs.Queryer
	async   bool
	queries [][]any
}

func (r *emptyJobReader) Query(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
	r.queries = append(r.queries, args)
	return emptyJobRows{}, nil
}

type schemaJobRow bool

func (row schemaJobRow) Scan(dst ...any) error {
	*dst[0].(*bool) = bool(row)
	return nil
}

func (r *emptyJobReader) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "to_regclass('public.async_text_queue')") {
		return schemaJobRow(r.async)
	}
	return r.Queryer.QueryRow(ctx, sql, args...)
}

func TestJobListRoutesAcceptExactStatusesAndReturnCountObjects(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const owner = "00000000-0000-0000-0000-000000000001"
	router := gin.New()
	user := router.Group("/api/v1", func(c *gin.Context) {
		c.Set(principalKey, auth.Principal{ID: owner, Domain: auth.User})
	})
	reader := &emptyJobReader{}
	RegisterJobRoutes(user, router.Group("/api/v1/admin"), jobs.NewWithQueryer(&pgxpool.Pool{}, reader))
	for _, path := range []string{
		"/api/v1/generations?type=image&status=succeeded&download_available=true",
		"/api/v1/admin/generations?type=image&status=failed&username=example&model_id=Vendor%2FModel%2B1",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var p struct {
			Items        []json.RawMessage `json:"items"`
			StatusCounts map[string]int64  `json:"status_counts"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Items == nil || p.StatusCounts == nil {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	if len(reader.queries) != 4 || reader.queries[0][0] != owner || reader.queries[0][2] != true || reader.queries[1][6] != "succeeded" || reader.queries[2][0] != "example" || reader.queries[2][4] != "Vendor/Model+1" || reader.queries[3][4] != "Vendor/Model+1" || reader.queries[3][6] != "failed" {
		t.Fatalf("list query arguments: %#v", reader.queries)
	}
	progress := httptest.NewRecorder()
	router.ServeHTTP(progress, httptest.NewRequest("GET", "/api/v1/generations?status=in_progress&limit=1", nil))
	if progress.Code != 200 || len(reader.queries) != 6 || reader.queries[5][5] != 2 || reader.queries[5][6] != "in_progress" {
		t.Fatalf("user alias/limit rejected: %d %s, queries %#v", progress.Code, progress.Body.String(), reader.queries)
	}
	offering := httptest.NewRecorder()
	router.ServeHTTP(offering, httptest.NewRequest("GET", "/api/v1/admin/generations?offering_id="+owner, nil))
	if offering.Code != 200 || len(reader.queries) != 8 || reader.queries[6][5] != owner || reader.queries[7][5] != owner {
		t.Fatalf("offering filter must cover both list and counts: %d %#v", offering.Code, reader.queries)
	}
	for _, path := range []string{
		"/api/v1/generations?status=unknown",
		"/api/v1/generations?download_available=maybe",
		"/api/v1/admin/generations?status=unknown",
		"/api/v1/admin/generations?status=in_progress",
		"/api/v1/admin/generations?model_id=demo%20image",
		"/api/v1/admin/generations?model_id=demo%00image",
		"/api/v1/admin/generations?model_id=one&model_id=two",
		"/api/v1/admin/generations?offering_id=not-a-uuid",
		"/api/v1/admin/generations?offering_id=" + owner + "&offering_id=" + owner,
		"/api/v1/admin/generations?model_id=example&offering_id=" + owner,
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), "INVALID_INPUT") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	if len(reader.queries) != 8 {
		t.Fatalf("invalid requests reached database: %#v", reader.queries)
	}
}

func TestClientMediaTaskListUsesOneOwnerScopedQueryForImagesAndVideos(t *testing.T) {
	const owner = "00000000-0000-0000-0000-000000000001"
	router := gin.New()
	user := router.Group("/api/v1", func(c *gin.Context) {
		c.Set(principalKey, auth.Principal{ID: owner, Domain: auth.User})
	})
	reader := &emptyJobReader{}
	RegisterJobRoutes(user, router.Group("/api/v1/admin"), jobs.NewWithQueryer(&pgxpool.Pool{}, reader))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/generations?type=media&limit=20", nil))
	if rec.Code != 200 || len(reader.queries) != 2 || reader.queries[0][0] != owner || reader.queries[0][1] != "media" || reader.queries[1][0] != owner || reader.queries[1][1] != "media" {
		t.Fatalf("media list not scoped to the logged-in owner: %d %s, queries %#v", rec.Code, rec.Body.String(), reader.queries)
	}
}

func TestAsyncJobFiltersExposeNoAccidentalLegacyQueue(t *testing.T) {
	const owner = "00000000-0000-0000-0000-000000000001"
	router := gin.New()
	user := router.Group("/api/v1", func(c *gin.Context) {
		c.Set(principalKey, auth.Principal{ID: owner, Domain: auth.User})
	})
	reader := &emptyJobReader{async: true}
	RegisterJobRoutes(user, router.Group("/api/v1/admin"), jobs.NewWithQueryer(&pgxpool.Pool{}, reader))
	for _, path := range []string{
		"/api/v1/generations?type=media_or_async_text&status=platform_queued",
		"/api/v1/admin/generations?status=platform_queue_failed",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"items":[]`) {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	if len(reader.queries) != 4 || reader.queries[1][0] != owner || reader.queries[1][1] != jobs.MediaOrAsyncText || reader.queries[1][6] != jobs.PlatformQueued || reader.queries[3][6] != jobs.PlatformQueueFailed {
		t.Fatalf("async route filters not passed to storage: %#v", reader.queries)
	}
}
