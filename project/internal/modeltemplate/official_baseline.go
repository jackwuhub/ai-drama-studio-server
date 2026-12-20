package modeltemplate

import (
	"encoding/json"

	"ai-drama-studio-server/internal/videoduration"
)

// OfficialSpec separates reference specifications from the defaults the
// current adapter actually supports. It is returned only to operators.
type OfficialSpec struct {
	Source string `json:"source"`
	Scope  string `json:"scope"`
	Detail string `json:"detail"`
}

const aicostDocs = "https://www.aicost.me/api-docs"

func officialEnum(name, label string, options []string, selected string) Field {
	f := Field{Name: name, Label: label, Type: "enum", Options: options}
	if selected != "" {
		f.Default, _ = json.Marshal(selected)
	}
	return f
}

func (s *CatalogSuggestion) applyOfficialBaseline(model string) {
	add := func(scope, detail string) {
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{aicostDocs, scope, detail})
	}
	var apply func(*Capability)
	switch model {
	case "gpt-image-2":
		add("确切型号 · 图片模型 §2–3", "文生图与图生图；官方插件提供 1K／2K／4K 的尺寸映射、JPEG／PNG，以及固定 1 张输出。当前适配器一次仅转发 1 张参考图；已上架规格不随基础配置改变。")
		apply = func(c *Capability) {
			if c.ID != "image_generation" || c.Adapter != "openai_image" {
				return
			}
			c.Parameters = append(c.Parameters,
				officialEnum("size", "尺寸", []string{"1024x1024", "1536x864", "864x1536", "1360x1024", "1024x1360", "1536x1024", "1024x1536", "2048x2048", "3072x1728", "1728x3072", "2720x2048", "2048x2720", "3072x2048", "2048x3072", "2880x2880", "3840x2160", "2160x3840", "3328x2496", "2496x3328", "3520x2336", "2336x3520"}, "3072x1728"),
				officialEnum("quality", "质量", []string{"auto"}, "auto"),
				officialEnum("output_format", "输出格式", []string{"jpeg", "png"}, "jpeg"),
				officialEnum("moderation", "内容审核", []string{"auto"}, "auto"))
		}
	case "gpt-image-2.6-sunburst":
		add("确切型号 · 图片模型 §2", "官方 GIF 样例：1024×1024、n=1、quality=auto、moderation=auto；不用于推断近名型号。")
		apply = func(c *Capability) {
			if c.ID != "image_generation" || c.Adapter != "openai_image" || len(c.Inputs) != 0 {
				return
			}
			c.Parameters = append(c.Parameters, officialEnum("size", "尺寸", []string{"1024x1024"}, "1024x1024"), officialEnum("output_format", "输出格式", []string{"gif"}, "gif"), officialEnum("quality", "质量", []string{"auto"}, "auto"), officialEnum("moderation", "内容审核", []string{"auto"}, "auto"))
		}
	case "gpt-image-2-4k", "gpt-image-2.5-flare-4k", "gpt-image-2.5-sunburst-4k", "gpt-image-2.6-flare", "gpt-image-2.6-flare-4k", "gpt-image-2.6-sunburst-4k":
		size := "2880×2880"
		if model == "gpt-image-2.6-flare" {
			size = "1024×1024"
		}
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"", "确切型号 · 平台已有实测", "文生图使用 OpenAI Images 格式；已有提示词请求尺寸样例为 " + size + "。不能由该样例推定支持全部尺寸、图生图或批量输出。"})
	case "gpt-image-2.6-flare-max", "gpt-image-2.6-sunburst-max":
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"", "图片系列 · 渠道变体待确认", "归类为图片生成。max 是目录变体标识，不能从同系列实测推断具体尺寸、图生图、输出格式或张数。"})
	case "gemini-3-pro-image-preview", "gemini-3.1-flash-image-preview":
		add("确切型号 · 图片模型 §4", "官方支持原生图片生成和 inlineData 参考图、1K／2K／4K。当前平台原生适配只发送 1K／1:1，最多 1 张参考图。")
		apply = func(c *Capability) {
			if c.ID == "image_generation" && c.Adapter == "gemini_image" {
				c.Parameters = append(c.Parameters, officialEnum("resolution", "分辨率", []string{"1K"}, "1K"), officialEnum("aspect_ratio", "比例", []string{"1:1"}, "1:1"))
			}
		}
	case "gemini-nano-banana-2.1":
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"", "确切渠道型号 · 平台已有实测", "原生 Gemini 图片生成；已有纯文本提示词生成样例为 1K／1:1，不从它推定图生图或其他分辨率。"})
	case "gemini-nano-banana-3", "gemini-nano-banana-3-8K":
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"https://ai.google.dev/gemini-api/docs/image-generation", "原厂系列参考 · 渠道别名待确认", "Nano Banana 属于图片生成系列。目录中的 3／8K 是渠道型号标识，不能据此认定对应原厂版本、可用分辨率或编辑协议。"})
	case "KL-magi-2-1080p-2":
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"", "确切型号 · 平台已有实测", "文生视频；已有纯提示词样例为 1080p／16:9／4 秒。该样例不是可选时长范围，也不代表参考图或视频输入已验证。"})
	case "wan3.0-720p-3", "wan3.0-1080p-4":
		add("确切型号 · 统一视频接口 §5.3 + 主目录", "对应 720p／1080p，官方时长 5–30 秒；目录声明最多 10 图／5 视频／5 音频。表单只预填参考值，运营可修改或关闭。")
		resolution := "720p"
		if model == "wan3.0-1080p-4" {
			resolution = "1080p"
		}
		apply = func(c *Capability) {
			if c.ID != "video_generation" {
				return
			}
			setReviewedVideo(c, resolution, true)
			setSuggestedDuration(c, 5, 30)
			c.Inputs[0].MaxCount = 10
			c.Inputs = append(c.Inputs, MediaInput{Name: "videos", Label: "参考视频", MaxCount: 5, MaxBytes: 20 << 20, MIMETypes: []string{"video/mp4"}}, audioSuggestion("audios", 5))
		}
	case "seedance-2.5-480p-2", "seedance-2.5-720p-2":
		add("系列接口 §5 + 确切型号主目录", "目录标注 4–30 秒、30 图／10 音频、不支持视频参考；仅作预填参考。")
		resolution := "480p"
		if model == "seedance-2.5-720p-2" {
			resolution = "720p"
		}
		apply = func(c *Capability) {
			if c.ID == "video_generation" {
				setReviewedVideo(c, resolution, true)
				setSuggestedDuration(c, 4, 30)
				c.Inputs = append(c.Inputs, audioSuggestion("audios", 10))
			}
		}
	case "seedance-2.0-lec-720p":
		add("系列接口 + 本地确切型号实测", "已测一张参考图、720p、16:9、5 秒。不从单次样例推断时长范围或其他媒体支持。")
		apply = func(c *Capability) {
			if c.ID == "video_generation" {
				setReviewedVideo(c, "720p", false)
			}
		}
	case "seedance2.0-cc-720p":
		add("系列接口 + 确切型号主目录", "目录标注 720p、4–15 秒、9 图／3 视频／3 音频。音频仅按目录预填，未经实测。")
		apply = func(c *Capability) {
			if c.ID == "video_generation" {
				setReviewedVideo(c, "720p", true)
				setSuggestedDuration(c, 4, 15)
				c.Inputs = append(c.Inputs, audioSuggestion("audios", 3))
			}
		}
	case "seedance2.5-full-720p", "seedance2.5-kk-720p", "minimax-h3-768p-930-8-22":
		add("系列接口 + 确切型号主目录", "目录素材规格仅供预填参考。H3 参考音频用 audio_reference；与成品音轨开关 audio 不同。")
		apply = func(c *Capability) {
			if c.ID != "video_generation" {
				return
			}
			if model == "minimax-h3-768p-930-8-22" {
				c.Inputs = append(c.Inputs, audioSuggestion("audio_reference", 3))
			} else {
				c.Inputs = append(c.Inputs, audioSuggestion("audios", 10))
			}
		}
	case "火山-超分-720p", "火山-超分-1080p":
		add("确切型号 · 视频超分", "单一 MP4/MOV 源视频；匹配型号的目标分辨率；30／60／120／240 fps（默认 30）。官方单文件 128 MiB，平台仍按较严的 80 MB 限制。")
	case "gpt-image-mj":
		add("确切型号 · MJ 图片", "官方支持生成、图片参考、混图及部分按钮动作；平台未接入该型号专用输出和交互，暂不预填可执行表单。")
	case "gpt-6.2-sol", "gemini-3.1-flash-lite", "claude-haiku-4-5-20251001":
		add("确切型号 · 官方文本请求示例", "仅导入目录和当前适配器共同支持的协议。官方示例中的输出 Token 数不是模型上限，不从例子推定采样范围。")
	case "deepseek-v4-pro":
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"https://api-docs.deepseek.com/quick_start/pricing/", "原厂接口 · DeepSeek", "原厂上下文 1M、最大输出 393216 Token；网关不能直接沿用原厂上限。"})
	case "glm-5.2", "glm-5.3", "glm-5.3-flash":
		section := "text"
		if model == "glm-5.3-flash" {
			section = "vlm"
		}
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"https://docs.bigmodel.cn/cn/guide/models/" + section + "/" + model, "原厂接口 · 智谱", "原厂上下文 1M、最大输出 128K Token；不作为 AICost 渠道的请求限额。"})
	case "kimi-k3", "kimi-k3.1-pro":
		slug := "kimi-k3-quickstart"
		if model == "kimi-k3.1-pro" {
			slug = "kimi-k3-1-pro-quickstart"
		}
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"https://platform.kimi.com/docs/guide/" + slug, "原厂接口 · Kimi", "原厂上下文 1M、原生最大输出参数为 max_completion_tokens；不能据此扩展网关参数。"})
	case "seedream-5.0-pro", "seedream-5.5":
		s.OfficialSpecs = append(s.OfficialSpecs, OfficialSpec{"https://docs.volcengine.com/docs/ark/image-generation-api?lang=zh", "原厂接口 · 火山方舟 Seedream", "原厂尺寸有 1K／1.5K／2K 或像素规格，支持参考图；不直接套用于 AICost 路由及型号。"})
	}
	for i := range s.Capabilities {
		c := &s.Capabilities[i]
		if apply != nil {
			apply(c)
		}
	}
}

func audioSuggestion(name string, count int) MediaInput {
	return MediaInput{Name: name, Label: "参考音频", MaxCount: count, MaxBytes: 8 << 20, MIMETypes: []string{"audio/wav", "audio/mpeg"}}
}

func setSuggestedDuration(c *Capability, lo, hi float64) {
	for i := range c.Parameters {
		if c.Parameters[i].Name == "duration_seconds" {
			c.Parameters[i].Minimum, c.Parameters[i].Maximum = &lo, &hi
		}
	}
}

func setReviewedVideo(c *Capability, resolution string, ranged bool) {
	// Remove only the two fields signalled by unstructured catalog hints.
	fields := c.Parameters[:0]
	for _, field := range c.Parameters {
		if field.Name != "duration_seconds" && field.Name != "resolution" {
			fields = append(fields, field)
		}
	}
	c.Parameters = append(fields, officialEnum("resolution", "分辨率", []string{resolution}, resolution))
	f := Field{Name: "duration_seconds", Label: "时长（秒）", Type: "integer", Default: json.RawMessage("5")}
	if ranged {
		lo, hi := float64(videoduration.MinimumSeconds), float64(videoduration.MaximumSeconds)
		f.Minimum, f.Maximum = &lo, &hi
	}
	c.Parameters = append(c.Parameters, f)
}
