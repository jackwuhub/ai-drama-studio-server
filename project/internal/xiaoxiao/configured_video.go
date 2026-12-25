package xiaoxiao

import (
	"context"
	"encoding/json"

	"ai-drama-studio-server/internal/upstreammedia"
)

// The platform has already validated operator-selected fields and staged
// uploads at trusted URLs. Submit once using the native video protocol.
func (c *Client) CreateConfiguredVideo(ctx context.Context, body json.RawMessage) (upstreammedia.VideoResult, error) {
	return c.ProbeVideo(ctx, body)
}

func (c *Client) GetConfiguredVideoStatus(ctx context.Context, hosts []string, id string) (upstreammedia.VideoStatus, error) {
	return c.withFrozenVideoHosts(hosts).ProbeVideoStatus(ctx, id)
}

func (c *Client) GetConfiguredVideoContent(ctx context.Context, hosts []string, id string) ([]byte, error) {
	return c.withFrozenVideoHosts(hosts).downloadProbeVideo(ctx, "configured-video", id)
}

// SubmitNativeVideo forwards the caller's generation options to the fixed
// provider endpoint. The provider validates model-specific options.
func (c *Client) SubmitNativeVideo(ctx context.Context, body json.RawMessage) (upstreammedia.VideoResult, error) {
	if ctx == nil || probeFields(body) == nil {
		return upstreammedia.VideoResult{}, upstreammedia.ErrVideoInput
	}
	return c.submitOpenAIVideo(ctx, body)
}
