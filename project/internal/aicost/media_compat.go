package aicost

import "ai-drama-studio-server/internal/upstreammedia"

// Shared media contracts retain these names for callers of the legacy adapter.
type (
	HTTPStatusError    = upstreammedia.HTTPStatusError
	ImageResult        = upstreammedia.ImageResult
	ImageEditReference = upstreammedia.ImageEditReference
	VideoResult        = upstreammedia.VideoResult
	VideoStatus        = upstreammedia.VideoStatus
	VideoUpload        = upstreammedia.VideoUpload
)

const (
	MaxImageEditReferences      = upstreammedia.MaxImageEditReferences
	MaxVideoMultipartParts      = upstreammedia.MaxVideoMultipartParts
	ImageRequestTooLargeMessage = upstreammedia.ImageRequestTooLargeMessage
)

var (
	ErrCredential           = upstreammedia.ErrCredential
	ErrTransport            = upstreammedia.ErrTransport
	ErrStatus               = upstreammedia.ErrStatus
	ErrResponse             = upstreammedia.ErrResponse
	ErrImageInput           = upstreammedia.ErrImageInput
	ErrImageRequestTooLarge = upstreammedia.ErrImageRequestTooLarge
	ErrVideoInput           = upstreammedia.ErrVideoInput
)

func NewSynchronousImageResult(requestID, reference string, image []byte) ImageResult {
	return upstreammedia.NewSynchronousImageResult(requestID, reference, image)
}

func SafeMediaFailureCode(code string) string { return upstreammedia.SafeMediaFailureCode(code) }
