package wallet

import (
	"encoding/json"
	"math"
	"regexp"
)

var consumptionResolution = regexp.MustCompile(`(?i)^(?:[1-9][0-9]{2,3}p|[124]k)$`)

// setUsageDetails exposes only recorded, user-safe usage fields. Older jobs
// may have no observation or usage record.
func (v *Consumption) setUsageDetails(observed, usage []byte) {
	const maxExact = 1<<53 - 1
	var o struct {
		Stream            *bool   `json:"stream"`
		Input             *uint64 `json:"input_tokens"`
		Output            *uint64 `json:"output_tokens"`
		Unavailable       bool    `json:"usage_unavailable"`
		OperatorConfirmed bool    `json:"operator_confirmed"`
		HasTask           *bool   `json:"_has_task"`
		Width             uint32  `json:"result_width"`
		Height            uint32  `json:"result_height"`
		Seconds           float64 `json:"actual_seconds"`
		Resolution        string  `json:"result_resolution"`
	}
	var u struct {
		Input   *uint64 `json:"uncached_input"`
		Output  *uint64 `json:"output"`
		Read    *uint64 `json:"cache_read"`
		Write   *uint64 `json:"cache_write"`
		Images  *uint64 `json:"images"`
		Seconds *uint64 `json:"seconds"`
	}
	safe := func(n *uint64) *uint64 {
		if n == nil || *n > maxExact {
			return nil
		}
		return n
	}
	if json.Unmarshal(observed, &o) == nil {
		v.Stream, v.InputTokens, v.OutputTokens = o.Stream, safe(o.Input), safe(o.Output)
	}
	if v.Type == "text" && v.Stream != nil {
		if *v.Stream {
			v.RequestMode = "流式"
		} else {
			v.RequestMode = "非流式"
		}
	}
	if v.Type == "video_generation" || v.Type == "video" {
		v.RequestMode = "异步"
	} else if (v.Type == "image_generation" || v.Type == "image_edit" || v.Type == "image") && o.HasTask != nil {
		if *o.HasTask {
			v.RequestMode = "异步"
		} else if o.Width > 0 && o.Height > 0 {
			v.RequestMode = "同步"
		}
	}
	if o.Unavailable || o.OperatorConfirmed {
		return
	}
	if v.Type == "image_generation" || v.Type == "image_edit" || v.Type == "image" {
		_ = json.Unmarshal(usage, &u)
		count := safe(u.Images)
		if count != nil && *count == 0 {
			count = nil
		}
		// A validated image result represents one image on the current adapter.
		if count == nil && o.Width > 0 && o.Height > 0 {
			one := uint64(1)
			count = &one
		}
		if count != nil {
			v.MediaUsage = &MediaUsage{Images: count}
		}
		return
	}
	if v.Type == "video_generation" || v.Type == "video" {
		_ = json.Unmarshal(usage, &u)
		m := MediaUsage{}
		if n := safe(u.Seconds); n != nil && *n > 0 {
			m.BillableSeconds = n
		}
		if o.Seconds > 0 && o.Seconds <= 86400 && !math.IsNaN(o.Seconds) && !math.IsInf(o.Seconds, 0) {
			m.VideoSeconds = &o.Seconds
		}
		if consumptionResolution.MatchString(o.Resolution) {
			m.Resolution = o.Resolution
		}
		if m.BillableSeconds != nil || m.VideoSeconds != nil || m.Resolution != "" {
			v.MediaUsage = &m
		}
		return
	}
	if o.Unavailable || o.OperatorConfirmed {
		return
	}
	if json.Unmarshal(usage, &u) != nil {
		return
	}
	v.CacheRead = safe(u.Read)
	// Token dimensions are meaningful for text and for media with explicit
	// token observations. Avoid presenting zero token counts for per-unit media.
	if v.Type == "text" && u.Input != nil && *u.Input <= maxExact &&
		(u.Read == nil || *u.Read <= maxExact) && (u.Write == nil || *u.Write <= maxExact) {
		total := *u.Input
		if u.Read != nil {
			total += *u.Read
		}
		if u.Write != nil {
			total += *u.Write
		}
		if v.InputTokens == nil {
			v.InputTokens = safe(&total)
		}
		if v.OutputTokens == nil {
			v.OutputTokens = safe(u.Output)
		}
	}
}
