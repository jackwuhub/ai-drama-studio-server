package generation

import (
	"slices"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
)

// The bytes and extension here are already decoded and checked by
// decodeEditImage, not taken from the client's MIME declaration.
func validatePublishedImageUpload(image []byte, extension string, slot *models.VideoUploadInput) error {
	if slot == nil {
		return nil
	}
	if len(image) == 0 || len(image) > slot.MaxBytes || !slices.Contains(slot.MIMETypes, "image/"+extension) {
		return ErrStoreInput
	}
	return nil
}

func validatePublishedImageReferences(images []upstreammedia.ImageEditReference, contract dispatchContract) error {
	slot := contract.PlatformImageUpload
	if len(images) < 2 || len(images) > requestlimit.ImageEditReferences || slot == nil || len(images) > slot.MaxCount ||
		contract.MediaInputTransport == "url" || contract.ImageWireProtocol != "" {
		return ErrAdmission
	}
	for _, image := range images {
		if err := validatePublishedImageUpload(image.Data, image.Extension, slot); err != nil {
			return err
		}
	}
	return nil
}
