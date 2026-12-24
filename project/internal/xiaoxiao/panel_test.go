package xiaoxiao

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPanelUsesReadOnlyFixedOriginAndTypedFields(t *testing.T) {
	calls := 0
	c, err := NewPanelClient("fixture-panel-token", func(rt http.RoundTripper) http.RoundTripper {
		if tr, ok := rt.(*http.Transport); !ok || tr.Proxy != nil {
			t.Fatal("panel transport must be direct")
		}
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.Method != http.MethodGet || req.URL.Scheme+"://"+req.URL.Host != PanelOrigin || req.Header.Get("Authorization") != "Bearer fixture-panel-token" || req.Body != nil || req.Header.Get("Cookie") != "" {
				t.Fatal("unexpected panel request")
			}
			switch req.URL.Path {
			case "/api/user/self":
				if req.URL.RawQuery != "" {
					t.Fatal("unexpected account query")
				}
				return fixtureResponse(200, `{"success":true,"data":{"quota":0,"used_quota":142,"request_count":7,"username":"private","access_token":"not exposed"}}`), nil
			case "/api/log/self":
				if req.URL.RawQuery != "p=1&page_size=10" {
					t.Fatal("incorrect bounded log query")
				}
				return fixtureResponse(200, `{"success":true,"data":{"page":1,"page_size":10,"total":18,"items":[{"id":18,"request_id":"request_1","quota":4,"type":2,"model_name":"h3-video","other":"private"},{"id":17,"request_id":"request_11","quota":8,"type":2,"model_name":"h3-video"},{"id":16,"request_id":"request_1","quota":-4,"type":6,"model_name":"h3-video"}]}}`), nil
			case "/api/task/self":
				if req.URL.RawQuery != "p=2&page_size=10" {
					t.Fatal("incorrect bounded task query")
				}
				return fixtureResponse(200, `{"success":true,"data":{"page":2,"page_size":10,"total":18,"items":[{"task_id":"task_1","status":"SUCCESS","quota":0,"data":"private"},{"task_id":"task_11","status":"FAILED"}]}}`), nil
			default:
				t.Fatal("unexpected panel path")
				return nil, nil
			}
		})
	})
	if err != nil || strings.Contains(fmt.Sprintf("%+v %#v", c, c), "fixture-panel-token") {
		t.Fatal("panel constructor failed or leaked token")
	}
	account, err := c.Account(t.Context())
	if err != nil || account.Quota != 0 || account.UsedQuota != 142 || account.RequestCount != 7 {
		t.Fatalf("unexpected account totals: %+v %v", account, err)
	}
	encoded, _ := json.Marshal(account)
	if strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), "access_token") {
		t.Fatal("account exposed unrelated properties")
	}
	logs, err := c.LogsForRequest(t.Context(), "request_1", 1, 10)
	if err != nil || len(logs) != 2 || logs[0].Quota == nil || *logs[0].Quota != 4 || logs[1].Quota == nil || *logs[1].Quota != -4 {
		t.Fatalf("exact log matching did not preserve distinct quota rows: %+v %v", logs, err)
	}
	tasks, err := c.TasksForID(t.Context(), "task_1", 2, 10)
	if err != nil || len(tasks) != 1 || tasks[0].Quota == nil || *tasks[0].Quota != 0 || tasks[0].Status != "SUCCESS" {
		t.Fatalf("exact task matching failed: %+v %v", tasks, err)
	}
	page, err := c.Tasks(t.Context(), 2, 10)
	if err != nil || len(page.Items) != 2 || page.Items[1].Quota != nil || page.Total != 18 || page.Page != 2 || page.PageSize != 10 || calls != 4 {
		t.Fatalf("bad tasks page: %+v %v", page, err)
	}
	if _, err := c.Tasks(t.Context(), MaxPanelPage+1, 10); !errors.Is(err, ErrPanelQuery) {
		t.Fatal("accepted excessive page")
	}
	if _, err := c.Logs(t.Context(), 1, MaxPanelPageSize+1); !errors.Is(err, ErrPanelQuery) {
		t.Fatal("accepted excessive page size")
	}
	if _, err := c.LogsForRequest(t.Context(), "other&query=1", 1, 10); !errors.Is(err, ErrPanelQuery) || calls != 4 {
		t.Fatal("invalid scoped ID contacted upstream")
	}
}

func TestPanelRejectsRedirectFailedEnvelopeAndUnboundedResponse(t *testing.T) {
	for _, tc := range []struct {
		name string
		resp func() *http.Response
		want error
	}{
		{"redirect", func() *http.Response {
			r := fixtureResponse(302, "private dump")
			r.Header.Set("Location", BaseURL+"/v1/models")
			return r
		}, ErrStatus},
		{"failure envelope", func() *http.Response { return fixtureResponse(200, `{"success":false,"message":"private dump"}`) }, ErrResponse},
		{"body limit", func() *http.Response { return fixtureResponse(200, strings.Repeat("x", maxPanelResponse+1)) }, ErrResponse},
		{"incomplete totals", func() *http.Response { return fixtureResponse(200, `{"success":true,"data":{"quota":100}}`) }, ErrResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c, err := NewPanelClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
				return roundTripFunc(func(*http.Request) (*http.Response, error) {
					calls++
					return tc.resp(), nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Account(t.Context()); !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private dump") || calls != 1 {
				t.Fatalf("unsanitized or redirected panel response: %v; %d calls", err, calls)
			}
		})
	}
}
