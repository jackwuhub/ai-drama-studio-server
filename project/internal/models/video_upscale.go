package models

import (
	"slices"

	"ai-drama-studio-server/internal/pricing"
)

const videoUpscaleMode = "video_upscale"
const videoUpscalePublicRule = "仅支持先用后付；按核对后的源视频实际用量结算，不提供报价或最高扣费预估。"

var primaryUpscale720ID = ChannelModelID(AICostPrimaryScope, "火山-超分-720p")
var primaryUpscale1080ID = ChannelModelID(AICostPrimaryScope, "火山-超分-1080p")

// VideoUpscaleResolution returns the fixed output resolution for the two
// supported AICost source-video transforms, not for general video generation.
func VideoUpscaleResolution(modelID string) string {
	switch modelID {
	case "火山-超分-720p", primaryUpscale720ID:
		return "720p"
	case "火山-超分-1080p", primaryUpscale1080ID:
		return "1080p"
	default:
		return ""
	}
}

func (m aicostModelSpec) videoUpscaleWire() bool {
	return VideoUpscaleResolution(m.ID) != "" && m.Type == "video" && m.billingUnit() == pricing.Second &&
		(slices.Contains(m.EndpointTypes, "openai") || slices.Contains(m.EndpointTypes, "openai-video"))
}
