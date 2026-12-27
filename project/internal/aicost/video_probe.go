package aicost

import (
	"context"
	"io"
	"mime"
	"net/http"
	"strings"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/upstreammedia"
)

// GetVideoContentProbed samples independent reads of the same fixed task endpoint.
func (c *Client) GetVideoContentProbed(ctx context.Context, id string) ([]byte, error) {
	if c == nil || c.http == nil || !validVideoTaskID(id) {
		return nil, ErrVideoInput
	}
	data, err := media.ProbeVideoStream(ctx, func(work context.Context, _ int) (io.ReadCloser, error) {
		req, err := http.NewRequestWithContext(work, http.MethodGet, c.endpoint+"/v1/videos/"+id+"/content", nil)
		if err != nil {
			return nil, ErrTransport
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
	})
	if err == media.ErrResultExpired {
		return nil, upstreammedia.ErrVideoResultExpired
	}
	return data, err
}
