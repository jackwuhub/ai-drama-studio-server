package media

import (
	"context"

	"ai-drama-studio-server/internal/jobs"
)

// MediaLookup returns a persisted result only for the authenticated owner of a
// successful, unexpired job. Implementations must check ownership and expiry
// against the database, rather than trusting request-supplied metadata.
type MediaLookup interface {
	LookupMedia(context.Context, string, string) (jobs.MediaResult, error)
}

// OwnerDownloader binds owner-scoped job lookup to reviewed model contracts.
// It accepts no client-provided URL, model or endpoint and exposes no HTTP route.
type OwnerDownloader struct {
	lookup     MediaLookup
	downloader *Downloader
}

func NewOwnerDownloader(registry *Registry, lookup MediaLookup) *OwnerDownloader {
	return &OwnerDownloader{lookup: lookup, downloader: NewDownloader(registry)}
}

// Download takes userID from authenticated server-side identity, not request
// parameters. LookupMedia must deny missing, foreign and expired jobs before a
// result reference is returned; no network operation precedes that lookup.
func (d *OwnerDownloader) Download(ctx context.Context, userID, jobID string) ([]byte, string, error) {
	if d == nil || d.lookup == nil || d.downloader == nil || d.downloader.registry == nil || ctx == nil || userID == "" || jobID == "" {
		return nil, "", ErrDenied
	}
	result, err := d.lookup.LookupMedia(ctx, userID, jobID)
	if err != nil {
		return nil, "", err
	}
	endpoint := Endpoint(result.Capability)
	if !validEndpoint(endpoint) || d.downloader.registry.ValidateResultURL(result.PublicModelID, endpoint, result.Reference) != nil {
		return nil, "", ErrDenied
	}
	data, typ, err := d.downloader.DownloadResult(ctx, result.PublicModelID, endpoint, func(context.Context) (string, error) {
		return result.Reference, nil
	})
	if err != nil {
		return nil, "", err
	}
	// A slow remote download can outlive the result validity window. Recheck
	// ownership, expiry and immutable metadata immediately before returning it.
	current, err := d.lookup.LookupMedia(ctx, userID, jobID)
	if err != nil || current != result {
		return nil, "", ErrDenied
	}
	return data, typ, nil
}
