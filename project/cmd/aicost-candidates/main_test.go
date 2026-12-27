package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
)

type fixture struct {
	fail bool
}

func (fixture) FetchModelIDs(context.Context) ([]string, error) { return []string{"gpt-image-2"}, nil }
func (f fixture) FetchCatalog(context.Context) ([]byte, error) {
	if f.fail {
		return nil, errors.New("unavailable")
	}
	return []byte(`{"success":true,"data":{"models":[{"model_name":"gpt-image-2","model_type":"language","supported_endpoint_types":["image-edit"],"description":"PRIVATE_DESCRIPTION","group_ratios":{"PRIVATE_GROUP":0.1},"model_price":199},{"model_name":"not-visible","model_type":"video"}]}}`), nil
}

func TestReportDoesNotEchoPrivateCatalogFields(t *testing.T) {
	var report bytes.Buffer
	if err := run(t.Context(), fixture{}, &report, time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"PRIVATE_", "model_price", "not-visible"} {
		if strings.Contains(report.String(), forbidden) {
			t.Fatalf("report retained restricted field %q", forbidden)
		}
	}
	if !strings.Contains(report.String(), `"kind": "image"`) {
		t.Fatal("report did not classify image endpoint")
	}
}

func TestFetchFailureDoesNotPublishPartialReport(t *testing.T) {
	var report bytes.Buffer
	if err := run(t.Context(), fixture{fail: true}, &report, time.Now()); err == nil || report.Len() > 0 {
		t.Fatal("failed upstream read must not emit a partial snapshot")
	}
}

func TestReplayLabelsReportWithoutLiveTimestamp(t *testing.T) {
	var report bytes.Buffer
	snapshot := `{"visible":["new-model"],"catalog":{"success":true,"data":{"models":[]}}}`
	if err := replaySnapshot(strings.NewReader(snapshot), &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.String(), `"source": "offline_snapshot"`) || strings.Contains(report.String(), "observed_at") || !strings.Contains(report.String(), `"kind": "unknown"`) {
		t.Fatal("replay result requires a historical source label and unknown classification")
	}
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestLiveReportUsesOnlyTwoReadOnlyAICostRequests(t *testing.T) {
	const credential = "sk-fixture-only"
	var paths []string
	client, err := aicost.NewClient(credential, func(http.RoundTripper) http.RoundTripper {
		return testTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "www.aicost.me" || req.URL.RawQuery != "" || req.Body != nil {
				return nil, errors.New("unexpected upstream request shape")
			}
			if req.Header.Get("Authorization") != "Bearer "+credential {
				return nil, errors.New("catalog calls did not share the same configured token")
			}
			paths = append(paths, req.URL.Path)
			var body string
			switch req.URL.Path {
			case "/v1/models":
				body = `{"data":[{"id":"fixture-video"}]}`
			case "/api/distributor/models":
				body = `{"success":true,"data":{"models":[{"model_name":"fixture-video","model_type":"language","supported_endpoint_types":["openai-video"]},{"model_name":"unlisted","model_type":"video"}]}}`
			default:
				return nil, fmt.Errorf("unexpected upstream path: %s", req.URL.Path)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(t.Context(), client, &out, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(paths, []string{"/v1/models", "/api/distributor/models"}) {
		t.Fatalf("unexpected calls: %v", paths)
	}
	for _, want := range []string{`"kind": "video"`, `"model_id": "fixture-video"`, `"source": "live_read_only"`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("report missing %s", want)
		}
	}
	if strings.Contains(out.String(), "unlisted") || strings.Contains(out.String(), credential) {
		t.Fatal("report leaked an unlisted candidate or the token")
	}
}
