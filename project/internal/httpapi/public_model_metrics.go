package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"ai-drama-studio-server/internal/models"
)

const modelMetricsURL = "https://www.aicost.me/api/public/model-stats/hourly"

var modelMetricsClient = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

type PublicModelMetrics struct {
	mu      sync.RWMutex
	rates   map[string]float64
	window  int
	updated time.Time
}

type modelWithMetrics struct {
	models.PublicModel
	ConnectivityRate          *float64 `json:"connectivity_rate,omitempty"`
	ConnectivityWindowMinutes int      `json:"connectivity_window_minutes,omitempty"`
}

func (m *PublicModelMetrics) project(item models.PublicModel) modelWithMetrics {
	out := modelWithMetrics{PublicModel: item}
	if m == nil {
		return out
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rate, ok := m.rates[item.MetricsModelID]; ok && time.Since(m.updated) < 10*time.Minute {
		out.ConnectivityRate = &rate
		out.ConnectivityWindowMinutes = m.window
	}
	return out
}

// RunPublicModelMetrics uses the same public 24h statistics as the operator
// portal, but reads them out of band. User reads never wait for AiCost and
// never trigger stale fallback or a partial amount reported as zero.
func (m *PublicModelMetrics) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		_ = m.refresh(ctx, modelMetricsClient)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *PublicModelMetrics) refresh(ctx context.Context, transport interface {
	Do(*http.Request) (*http.Response, error)
}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelMetricsURL, nil)
	if err != nil {
		return err
	}
	resp, err := transport.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	const maxBytes = 8 << 20
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBytes {
		return errors.New("invalid statistics response")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return errors.New("invalid statistics response size")
	}
	var body struct {
		Success bool `json:"success"`
		Data    struct {
			Window int `json:"window_minutes"`
			Models []struct {
				ID        string   `json:"model_name"`
				Rate      *float64 `json:"success_rate"`
				Available bool     `json:"success_rate_available"`
			} `json:"models"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &body) != nil || !body.Success || body.Data.Window <= 0 || body.Data.Window > 10080 || body.Data.Models == nil {
		return errors.New("invalid statistics payload")
	}
	rates := make(map[string]float64)
	for _, row := range body.Data.Models {
		if row.ID != "" && len(row.ID) <= 160 && row.Available && row.Rate != nil && *row.Rate >= 0 && *row.Rate <= 100 {
			rates[row.ID] = *row.Rate
		}
	}
	m.mu.Lock()
	m.rates, m.window, m.updated = rates, body.Data.Window, time.Now()
	m.mu.Unlock()
	return nil
}
