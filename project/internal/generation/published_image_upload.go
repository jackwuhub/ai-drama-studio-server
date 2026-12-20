package generation

import (
	"slices"

	"ai-drama-studio-server/internal/models"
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
