package generation

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestAICostDirectReceiptOneHourNeverExtendedOnRead(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	expiry := now.Add(time.Hour)
	const link = "https://cdn.example.org/images/result.jpg?signature=asset-only"
	d := dispatchRecord{Scope: "channel:aicost", Capability: "image_generation", Downloadable: true}
	o, err := aicostImageObservation(d, pricing.Image, upstreammedia.NewSynchronousImageResult("req", link, nil))
	if err != nil || o.Usage.Images != 1 || o.Reference == link || o.HostedURL != "" || o.ImageCachePending {
		t.Fatal("valid CDN receipt did not become an unhosted observation", err)
	}
	tx := &storeTx{t: t, steps: []storeStep{rowStep("clock_timestamp() + interval '1 hour'", expiry)}}
	d.Observation, err = (repository{tx: tx}).encodeObservation(t.Context(), &o)
	if err != nil || o.Expires == nil || !o.Expires.Equal(expiry) || len(tx.steps) != 0 {
		t.Fatal("result expiry did not persist from completion", err)
	}
	for _, firstRead := range []time.Time{now, expiry.Add(-time.Nanosecond)} {
		if got, err := readAICostDirectURL(d, firstRead); err != nil || got != link {
			t.Fatal("valid direct receipt is not readable during its original window", err)
		}
	}
	if _, err := readAICostDirectURL(d, expiry); !errors.Is(err, jobs.ErrNotFound) {
		t.Fatal("expiry must apply on the first read too", err)
	}
	encodedAgain, err := (repository{}).encodeObservation(t.Context(), &o)
	if err != nil || string(encodedAgain) != string(d.Observation) {
		t.Fatal("re-encoding a direct receipt changed its expiry", err)
	}
	d.Downloadable = false
	if _, err := readAICostDirectURL(d, now); !errors.Is(err, jobs.ErrNotFound) {
		t.Fatal("direct URL escaped the ownership/availability gate", err)
	}
}

func TestAICostDirectReceiptBindingAndNoLegacyFallback(t *testing.T) {
	const link = "https://cdn.example.org/out.mp4"
	d := dispatchRecord{Scope: "channel:aicost", Capability: "video_generation", TaskID: "task_1", Downloadable: true,
		RequestParameters: json.RawMessage(`{"seconds":8}`)}
	video := upstreammedia.VideoStatus{TaskID: "task_1", Status: "completed", ResultURL: link, DurationSeconds: 7, Width: 1280, Height: 720}
	o, err := aicostVideoObservation(d, pricing.Second, video)
	if err != nil || o.Usage.Seconds != 7 || o.ActualSeconds != 7 || o.RequestedSeconds != 8 || o.ResultResolution != "720p" {
		t.Fatal("video evidence must use reported, not requested, output duration", err)
	}
	video.DurationSeconds = 0
	if o, err := aicostVideoObservation(d, pricing.Second, video); err != nil || !o.UsageUnavailable || o.Usage.Seconds != 0 {
		t.Fatal("missing duration should not prevent delivery or invent billable seconds", err)
	}
	for _, bad := range []upstreammedia.VideoStatus{
		{TaskID: "other", Status: "completed", ResultURL: link},
		{TaskID: d.TaskID, Status: "running", ResultURL: link},
		{TaskID: d.TaskID, Status: "completed", ResultURL: "https://www.aicost.me/v1/videos/task_1/content"},
	} {
		if _, err := aicostVideoObservation(d, pricing.Second, bad); !errors.Is(err, ErrEvidence) {
			t.Fatal("unbound or authenticated video receipt was accepted", err)
		}
	}
	for _, scope := range []string{"default", "channel:xiaoxiao", "aicost", "channel:AICost"} {
		d.Scope = scope
		if aicostDirectMedia(d) || validAICostDirectReceipt(d, o) {
			t.Fatalf("direct delivery was enabled outside exact AICost scope: %q", scope)
		}
	}
}

func TestAICostDirectImageBatchFailsClosedOnUnsafeMember(t *testing.T) {
	d := dispatchRecord{Scope: "channel:aicost", Capability: "image_generation"}
	const first = "https://cdn.example.org/result/first.png"
	for _, second := range []string{"", first, "http://cdn.example.org/result/second.png", "https://cdn.example.org/result/second.png?api_key=secret"} {
		img := upstreammedia.NewSynchronousImageResult("req_1", first, nil).
			WithAdditionalImages([]upstreammedia.ImageOutput{{Reference: second}})
		if _, err := aicostImageObservation(d, pricing.Image, img); !errors.Is(err, ErrEvidence) {
			t.Fatal("unsafe or duplicate batch member was published or billed as a shorter batch", err)
		}
	}
}

type directDeliveryVideoClient struct {
	MediaUpstream // any API other than GetVideoStatus would panic
	status        func(context.Context, string) (upstreammedia.VideoStatus, error)
}

func (c directDeliveryVideoClient) GetVideoStatus(ctx context.Context, task string) (upstreammedia.VideoStatus, error) {
	return c.status(ctx, task)
}

type directDeliveryTestTx struct{ *storeTx }

func (directDeliveryTestTx) Rollback(context.Context) error { return nil }
func (directDeliveryTestTx) Commit(context.Context) error   { return nil }

func TestAICostDirectDeliveryPollsOriginalTaskWithoutCacheOrStatement(t *testing.T) {
	const link = "https://cdn.example.org/result/video.mp4"
	d := dispatchRecord{Scope: "channel:aicost", Capability: "video_generation", Status: "running", TaskID: "task_1",
		CallID: testCall, JobID: testJob, NeedsWorkerBill: true,
		Constraints: json.RawMessage(`{"platform_owned":true,"response_billing_unit":"second","channel_mapping":{"version":1,"task_fields":{"status":"/nested/state"}}}`)}
	for _, state := range []string{"processing", "completed"} {
		t.Run(state, func(t *testing.T) {
			var calls int
			client := directDeliveryVideoClient{status: func(ctx context.Context, task string) (upstreammedia.VideoStatus, error) {
				calls++
				mapping, ok := channelmap.From(ctx)
				if task != d.TaskID || !upstreammedia.RequiresAnonymousResultURL(ctx) || !ok || mapping.Task["status"] != "/nested/state" {
					t.Fatal("poll did not preserve the original task and frozen mapping")
				}
				progress := 25.0
				if state == "completed" {
					progress = 100
				}
				return upstreammedia.VideoStatus{TaskID: task, Status: state, Progress: &progress, ResultURL: link}, nil
			}}
			tx := &storeTx{t: t, steps: []storeStep{
				rowStep("attname='progress'", true),
				{sql: "SET progress=$2::jsonb", exec: func(args []any) (pgconn.CommandTag, error) {
					var p taskProgress
					if args[0] != testJob || json.Unmarshal(args[1].([]byte), &p) != nil || p.CacheRequired || p.Percent == nil || (state == "processing" && (p.Stage != "generating" || *p.Percent != 25)) || (state == "completed" && p.Stage != "fetching_result") {
						t.Fatal("AICost task progress did not use the shared non-cache stage")
					}
					return pgconn.NewCommandTag("UPDATE 1"), nil
				}},
			}}
			if state == "completed" {
				expiry := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC).Add(time.Hour)
				tx.steps = append(tx.steps, rowStep("clock_timestamp() + interval '1 hour'", expiry),
					storeStep{sql: "UPDATE public.upstream_calls c SET observed_result=", exec: func(args []any) (pgconn.CommandTag, error) {
						var o observedGeneration
						if args[0] != testCall || json.Unmarshal(args[1].([]byte), &o) != nil || len(o.DirectURLs) != 1 || o.DirectURLs[0] != link || o.HostedURL != "" || o.VideoCachePending || o.Expires == nil || !o.Expires.Equal(expiry) {
							t.Fatal("persisted completion did not retain the direct delivery receipt only")
						}
						return pgconn.NewCommandTag("UPDATE 1"), nil
					}}, storeStep{sql: "UPDATE public.upstream_calls c SET status='succeeded'", exec: func(_ []any) (pgconn.CommandTag, error) {
						return pgconn.NewCommandTag("UPDATE 1"), nil
					}})
			}
			d.AICostTerms = &aicostBillingTerms{CredentialRef: "fixture-original"}
			s := &Service{AICostEnabled: true, DB: rawMediaMockDB{tx: directDeliveryTestTx{tx}}, Exits: map[string]UpstreamClients{d.Scope: {Media: client, AICostCredentialRef: "fixture-replaced"}}}
			if _, err := s.refreshAICostDirectDelivery(t.Context(), d); !errors.Is(err, ErrServiceUnavailable) || calls != 0 {
				t.Fatal("replacement credential attempted to poll the original task")
			}
			s.Exits[d.Scope] = UpstreamClients{Media: client, AICostCredentialRef: "fixture-original"}
			if _, err := s.refreshAICostDirectDelivery(t.Context(), d); err != nil || calls != 1 || len(tx.steps) != 0 {
				t.Fatalf("direct poll did not finish on one metadata read: %v", err)
			}
		})
	}
}
