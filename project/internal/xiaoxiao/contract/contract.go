// Package contract contains wire and evidence boundaries shared by the catalog
// projection, diagnostics, and Xiaoxiao runtime adapters.
package contract

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ValidModelID checks that an exact bound supplier ID is safe in a JSON body.
// It is not catalog eligibility; the application's frozen contract decides that.
func ValidModelID(id string) bool {
	return id != "" && len(id) <= 200 && utf8.ValidString(id) && strings.TrimSpace(id) == id &&
		!strings.ContainsFunc(id, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) && r != ' '
		})
}

const (
	MaxTextOutputTokens = 4096 // Local platform safety limit, not an upstream quota.
	MinVideoSeconds     = 4
	MaxVideoSeconds     = 30
	MaxVideoPromptChars = 8000
	VideoResolution     = "480p" // Only this billing tier is currently supported.
	DefaultVideoRatio   = "16:9"
	DefaultImageSize    = "1024x1024"
	MaxImageEditBytes   = 764 << 10 // Conservative platform limit, not a supplier limit.
)

func ImageDimensions(size string) (uint32, uint32) {
	w, h, ok := strings.Cut(size, "x")
	if !ok || len(w) < 3 || len(w) > 4 || len(h) < 3 || len(h) > 4 {
		return 0, 0
	}
	width, wErr := strconv.ParseUint(w, 10, 32)
	height, hErr := strconv.ParseUint(h, 10, 32)
	// Platform safety limits only; exact upstream options remain per model.
	if wErr != nil || hErr != nil || strconv.FormatUint(width, 10) != w || strconv.FormatUint(height, 10) != h ||
		width < 256 || height < 256 || width > 4096 || height > 4096 || width*height > 8<<20 {
		return 0, 0
	}
	return uint32(width), uint32(height)
}

func videoRatio(ratio string) (int, int) {
	switch ratio {
	case DefaultVideoRatio:
		return 16, 9
	case "9:16":
		return 9, 16
	case "21:9":
		return 21, 9
	case "4:3":
		return 4, 3
	case "1:1":
		return 1, 1
	case "3:4":
		return 3, 4
	default:
		return 0, 0
	}
}

func ValidVideoAspect(ratio string) bool {
	w, _ := videoRatio(ratio)
	return w > 0
}

func ValidVideoPrompt(prompt string) bool {
	return utf8.ValidString(prompt) && utf8.RuneCountInString(prompt) <= MaxVideoPromptChars &&
		!strings.ContainsRune(prompt, 0) && strings.TrimSpace(prompt) != ""
}

// MatchesVideoGeometry verifies that the short edge is in the billed 480p tier
// and geometry agrees with the requested aspect up to codec edge alignment.
// Legacy 16:9 receipts provided height only; preserve that evidence standard
// only for 16:9. Other aspect ratios require both dimensions.
func MatchesVideoGeometry(ratio string, width, height int) bool {
	w, h := videoRatio(ratio)
	if w == 0 || width < 0 || width > 8192 || height <= 0 || height > 8192 {
		return false
	}
	if width == 0 {
		return ratio == DefaultVideoRatio && height == 480
	}
	if min(width, height) != 480 || (w < h && width >= height) || (w > h && width <= height) {
		return false
	}
	if w == h {
		return width == height
	}
	delta := width*h - height*w
	return delta >= -16*min(w, h) && delta <= 16*min(w, h)
}
