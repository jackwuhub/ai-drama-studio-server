package xiaoxiao

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/upstreammedia"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func (c *Client) GetVideoContentProbed(ctx context.Context, id string) ([]byte, error) {
	return c.probedVideoContent(ctx, "xiaoxiao-video", id, true)
}
func (c *Client) GetConfiguredVideoContentProbed(ctx context.Context, hosts []string, id string) ([]byte, error) {
	return c.withFrozenVideoHosts(hosts).probedVideoContent(ctx, "configured-video", id, false)
}
func (c *Client) GetVideoContentWithContractProbed(ctx context.Context, spec xiao.VideoContract, hosts []string, id string) ([]byte, error) {
	if !spec.Valid() {
		return nil, upstreammedia.ErrVideoInput
	}
	c = c.withFrozenVideoHosts(hosts)
	return c.probedVideoContent(ctx, "xiaoxiao-video", id, spec.Model == xiao.LegacyVideoModel && !spec.PromptOnly && !spec.FramesOnly)
}

func (c *Client) probedVideoContent(ctx context.Context, model, id string, legacy bool) ([]byte, error) {
	var raw string
	if legacy {
		output, err := c.pollVideo(ctx, id)
		if err != nil || output.Status != "succeeded" {
			return nil, ErrResponse
		}
		raw = output.Outputs[0].DownloadURL
	} else {
		output, err := c.pollProbeVideo(ctx, id)
		if err != nil || output.Status != "succeeded" {
			return nil, ErrResponse
		}
		raw, err = c.probeVideoURL(output)
		if err != nil {
			return nil, err
		}
	}
	if c == nil || !validResultURL(raw) {
		return nil, ErrResponse
	}
	registry, err := media.NewRegistry([]media.Contract{{ModelID: model, Endpoint: media.VideoGeneration,
		Reviewed: true, ContractPassed: true, Fields: map[string]media.Field{"prompt": {Required: true, Values: []string{"unused"}}}, ResultHosts: c.mediaHosts}})
	if err != nil {
		return nil, err
	}
	downloader := media.NewDownloader(registry)
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, ErrResponse
	}
	// The official origin can authenticate range requests. Only use the
	// resumable path for a private staging writer and this fixed origin.
	if parsed.Scheme == "https" && parsed.Host == "xiaoxiao.lat" && parsed.User == nil && media.HasVideoDestination(ctx) {
		err := media.DownloadResumableVideo(ctx, func(work context.Context, index int, offset int64, etag string) (*http.Response, error) {
			return c.openOfficialVideoRange(work, raw, offset, etag)
		})
		if errors.Is(err, media.ErrResultExpired) {
			return nil, upstreammedia.ErrVideoResultExpired
		}
		return nil, err
	}
	probe := media.ProbeVideoStream
	// Replace slow official requests while keeping five probes active.
	if parsed.Scheme == "https" && parsed.Host == "xiaoxiao.lat" && parsed.User == nil {
		probe = media.ProbeVideoStreamWithReplacement
	}
	data, err := probe(ctx, func(work context.Context, index int) (io.ReadCloser, error) {
		if parsed.Scheme == "https" && parsed.Host == "xiaoxiao.lat" && parsed.User == nil {
			return c.openOfficialVideo(work, raw)
		}
		return downloader.OpenVideoResult(work, model, raw, index)
	})
	if errors.Is(err, media.ErrResultExpired) {
		return nil, upstreammedia.ErrVideoResultExpired
	}
	return data, err
}

// Authorization is restricted to the fixed official origin and never follows redirects.
func (c *Client) openOfficialVideo(ctx context.Context, raw string) (io.ReadCloser, error) {
	u, err := url.Parse(raw)
	if c == nil || c.http == nil || err != nil || u.Scheme != "https" || u.Host != "xiaoxiao.lat" || u.User != nil || !validResultURL(raw) {
		return nil, ErrResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, ErrResponse
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "video/mp4")
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrTransport
	}
	if resp.StatusCode == http.StatusGone {
		resp.Body.Close()
		return nil, media.ErrResultExpired
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	enc := strings.TrimSpace(resp.Header.Get("Content-Encoding"))
	if resp.StatusCode != http.StatusOK || resp.ContentLength > media.MaxGeneratedVideoBytes || err != nil || typ != "video/mp4" || enc != "" && !strings.EqualFold(enc, "identity") {
		resp.Body.Close()
		return nil, ErrResponse
	}
	return media.VideoDownloadBody(resp), nil
}

// openOfficialVideoRange never sends credentials to a redirect or another host.
func (c *Client) openOfficialVideoRange(ctx context.Context, raw string, offset int64, etag string) (*http.Response, error) {
	u, err := url.Parse(raw)
	if c == nil || c.http == nil || err != nil || u.Scheme != "https" || u.Host != "xiaoxiao.lat" || u.User != nil || !validResultURL(raw) {
		return nil, ErrResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, ErrResponse
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "video/mp4")
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
		if etag != "" {
			req.Header.Set("If-Range", etag)
		}
	}
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrTransport
	}
	if resp.StatusCode == http.StatusGone {
		resp.Body.Close()
		return nil, media.ErrResultExpired
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, ErrResponse
	}
	return resp, nil
}
