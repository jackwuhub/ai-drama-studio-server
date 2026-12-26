package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"ai-drama-studio-server/internal/skills"
	"github.com/gin-gonic/gin"
)

type wailsSkillOptionReader interface {
	WailsRemoteOptions(context.Context, string, string, string, string) ([]skills.WailsOption, error)
}

type wailsSkillPreviews interface {
	Has(string) bool
	Get(string) (skills.WailsPreview, bool)
}

func registerWailsSkillRoutes(group *gin.RouterGroup, catalog wailsSkillOptionReader, previews wailsSkillPreviews) {
	uploads, _ := catalog.(uploadedPreviewReader)
	// Older desktop builds use these paths. Keep their wire format while
	// resolving options through the same scene catalog as the current API.
	group.GET("/skills/stages", func(c *gin.Context) {
		if len(c.Request.URL.Query()) != 0 {
			authError(c, 422, "INVALID_INPUT", "Skill 目录查询参数无效")
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"items": skills.WailsRemoteStages()})
	})
	group.GET("/skills/options", func(c *gin.Context) {
		query := c.Request.URL.Query()
		stage := c.Query("stage")
		if len(query) != 1 || len(query["stage"]) != 1 || stage == "" {
			authError(c, 422, "INVALID_INPUT", "请选择有效的 Skill 阶段")
			return
		}
		phase, asset := legacySkillScene(stage)
		if phase == "!" {
			authError(c, 422, "INVALID_INPUT", "请选择有效的 Skill 阶段")
			return
		}
		items, err := catalog.WailsRemoteOptions(c.Request.Context(), stage, phase, "", asset)
		if errors.Is(err, skills.ErrInvalidManual) {
			authError(c, 422, "INVALID_INPUT", "请选择有效的 Skill 阶段")
			return
		}
		if err != nil {
			authError(c, 500, "INTERNAL_ERROR", "Skill 目录暂不可用")
			return
		}
		if items == nil {
			items = []skills.WailsOption{}
		}
		for i := range items {
			if previews.Has(items[i].ID) || items[i].HasUploadedPreview() {
				items[i].PreviewURL = group.BasePath() + "/skills/previews/" + items[i].ID
			}
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	group.GET("/skills/previews/:id", skillPreviewHandler(previews, uploads))
	group.GET("/skills", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !validSkillQuery(c, true) {
			return
		}
		stage, phase, assetKind := c.Query("stage"), c.Query("phase"), c.Query("asset_kind")
		if id := c.Query("preview"); id != "" {
			if stage != "" || phase != "" || assetKind != "" || c.Query("source_mode") != "" {
				authError(c, 422, "INVALID_INPUT", "样图查询不能与阶段参数混用")
				return
			}
			serveSkillPreview(c, id, previews, uploads)
			return
		}
		if stage == "" {
			if phase != "" || assetKind != "" || c.Query("source_mode") != "" {
				authError(c, 422, "INVALID_INPUT", "请选择有效的 Skill 阶段")
				return
			}
			c.JSON(http.StatusOK, gin.H{"items": skills.WailsRemoteStages(), "scenes": []gin.H{
				{"profile": skills.WailsRemoteProfile, "stage": "storyboard", "phase": "draft", "label": "直接分镜初稿", "option_kinds": []string{}},
				{"profile": skills.WailsRemoteProfile, "stage": "storyboard", "phase": "direct_photography", "label": "组内摄影切镜", "option_kinds": []string{"cinema"}},
				{"stage": "storyboard", "phase": skills.WailsPhotographyPhase, "label": "定稿摄影", "option_kinds": []string{"cinema"}},
				{"stage": "video_prompt", "phase": skills.WailsLockedVideoPhase, "label": "定稿视频提示词精修", "option_kinds": []string{"video_profile"}},
				{"stage": "asset_prompt", "asset_kind": "scene", "label": "场景设定图", "option_kinds": []string{"art", "era", "cinema"}},
				{"stage": "asset_prompt", "asset_kind": "character", "label": "角色设定图", "option_kinds": []string{"art", "era"}},
				{"stage": "asset_prompt", "asset_kind": "prop", "label": "道具设定图", "option_kinds": []string{"art", "era"}},
			}})
			return
		}
		serveSkillOptions(c, catalog, previews, group.BasePath()+"/skills?preview=")
	})
}

// legacySkillScene is used only when an older client cannot send a phase.
// New clients must specify the actual scene explicitly.
func legacySkillScene(stage string) (phase, asset string) {
	switch stage {
	case "outline", "script", "entities", "derivatives":
		return "", ""
	case "storyboard":
		return skills.WailsPhotographyPhase, ""
	case "asset_prompt":
		return "", "scene" // Includes the art and era choices used by old clients.
	case "video_prompt":
		return skills.WailsLockedVideoPhase, ""
	default:
		return "!", ""
	}
}

func validSkillQuery(c *gin.Context, allowPreview bool) bool {
	for key, values := range c.Request.URL.Query() {
		if len(values) == 1 && values[0] != "" {
			switch key {
			case "stage", "phase", "asset_kind", "source_mode":
				continue
			case "preview":
				if allowPreview {
					continue
				}
			}
		}
		authError(c, 422, "INVALID_INPUT", "Skill 目录查询参数无效")
		return false
	}
	return true
}

func serveSkillOptions(c *gin.Context, catalog wailsSkillOptionReader, previews wailsSkillPreviews, previewPrefix string) {
	stage := c.Query("stage")
	if stage == "" {
		authError(c, 422, "INVALID_INPUT", "请选择有效的 Skill 阶段")
		return
	}
	items, err := catalog.WailsRemoteOptions(c.Request.Context(), stage, c.Query("phase"), c.Query("source_mode"), c.Query("asset_kind"))
	if errors.Is(err, skills.ErrInvalidManual) {
		authError(c, 422, "INVALID_INPUT", "请选择有效的 Skill 阶段")
		return
	}
	if err != nil {
		authError(c, 500, "INTERNAL_ERROR", "Skill 目录暂不可用")
		return
	}
	for i := range items {
		if previews.Has(items[i].ID) || items[i].HasUploadedPreview() {
			items[i].PreviewURL = previewPrefix + items[i].ID
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

type uploadedPreviewReader interface {
	UploadedSkillPreview(context.Context, string) (skills.WailsPreview, error)
}

func skillPreviewHandler(previews wailsSkillPreviews, uploads uploadedPreviewReader) gin.HandlerFunc {
	return func(c *gin.Context) {
		serveSkillPreview(c, c.Param("id"), previews, uploads)
	}
}

func serveSkillPreview(c *gin.Context, id string, previews wailsSkillPreviews, uploads uploadedPreviewReader) {
	asset, ok := previews.Get(id)
	if !ok && uploads != nil {
		var err error
		asset, err = uploads.UploadedSkillPreview(c.Request.Context(), id)
		if err != nil && !errors.Is(err, skills.ErrManualMissing) {
			skillWorkbenchError(c, err)
			return
		}
		ok = err == nil
	}
	if !ok {
		authError(c, 404, "NOT_FOUND", "样图不存在")
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(200, asset.MIME, asset.Data)
}

type workbenchCatalogReader interface {
	WorkbenchCatalog(context.Context) ([]skills.WorkbenchCategory, error)
}

type workbenchLibraryReader interface {
	Library(context.Context) (skills.ManualLibrary, error)
	Document(context.Context, string) (skills.ManualDocument, error)
}

type workbenchSkillResolver interface {
	AssembleTextSystem(context.Context, skills.StageRequest) (string, error)
}

type workbenchManualReader interface {
	WorkbenchManuals(context.Context, string) ([]skills.WorkbenchManual, error)
}

func registerSkillWorkbenchCatalog(admin *gin.RouterGroup, reader workbenchCatalogReader, previews wailsSkillPreviews) {
	const previewsPath = "/skill-catalog/previews/"
	if options, ok := reader.(wailsSkillOptionReader); ok {
		admin.GET("/skill-options", func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			if validSkillQuery(c, false) {
				serveSkillOptions(c, options, previews, admin.BasePath()+previewsPath)
			}
		})
	}
	if resolver, ok := reader.(workbenchSkillResolver); ok {
		admin.POST("/skill-rehearsal", func(c *gin.Context) {
			var input struct {
				Stage      string   `json:"stage"`
				Phase      string   `json:"phase"`
				Profile    string   `json:"profile"`
				Episode    int      `json:"episode"`
				AssetKind  string   `json:"asset_kind"`
				SourceMode string   `json:"source_mode"`
				OptionIDs  []string `json:"option_ids"`
				StoryText  string   `json:"story_text"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&input); err != nil || decoder.Decode(new(any)) != io.EOF {
				skillWorkbenchError(c, skills.ErrInvalidManual)
				return
			}
			if input.Profile == "" {
				input.Profile = skills.WailsRemoteProfile
			}
			if input.Profile != skills.WailsRemoteProfile || !skills.ValidSkillInvocation(input.Profile, input.Stage, input.Phase, input.SourceMode, input.Episode) {
				skillWorkbenchError(c, skills.ErrInvalidManual)
				return
			}
			trace := skills.SkillTrace{Manuals: []skills.SkillManualRef{}}
			prompt, err := resolver.AssembleTextSystem(c.Request.Context(), skills.StageRequest{
				Stage: input.Stage, Phase: input.Phase, Profile: input.Profile, Episode: input.Episode, AssetKind: input.AssetKind, SourceMode: input.SourceMode,
				OptionIDs: input.OptionIDs, StoryText: input.StoryText, Trace: &trace,
			})
			if errors.Is(err, skills.ErrWailsOptionUnavailable) {
				authError(c, 422, "SKILL_OPTION_UNAVAILABLE", "所选手册未配置或已不可用")
				return
			}
			if err != nil {
				skillWorkbenchError(c, err)
				return
			}
			c.Header("Cache-Control", "no-store")
			headers := trace.ManifestHeaders()
			var manifest json.RawMessage
			if encoded := headers["X-Skill-Manifest"]; encoded != "" {
				if decoded, err := base64.RawURLEncoding.DecodeString(encoded); err == nil {
					manifest = decoded
				}
			}
			c.JSON(http.StatusOK, gin.H{"stage": input.Stage, "phase": input.Phase, "manuals": trace.Manuals, "recognition": trace.Recognition, "assembled_bytes": len(prompt),
				"manifest_headers": headers, "manifest": manifest})
		})
	}
	if library, ok := reader.(workbenchLibraryReader); ok {
		admin.GET("/skill-library", func(c *gin.Context) {
			if key, detail := c.GetQuery("path"); detail {
				document, err := library.Document(c.Request.Context(), key)
				if err != nil {
					skillWorkbenchError(c, err)
					return
				}
				c.Header("Cache-Control", "no-store")
				c.JSON(http.StatusOK, document)
				return
			}
			result, err := library.Library(c.Request.Context())
			if err != nil {
				skillWorkbenchError(c, err)
				return
			}
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, result)
		})
	}
	admin.GET("/skill-catalog", func(c *gin.Context) {
		categories, err := reader.WorkbenchCatalog(c.Request.Context())
		if err != nil {
			authError(c, 500, "INTERNAL_ERROR", "Skill 分类目录暂不可用")
			return
		}
		for i := range categories {
			for j := range categories[i].Items {
				item := &categories[i].Items[j]
				item.Editable = false
				if previews.Has(item.ID) || item.HasUploadedPreview() {
					item.PreviewURL = admin.BasePath() + previewsPath + item.ID
				}
			}
		}
		c.JSON(http.StatusOK, gin.H{"categories": categories})
	})
	uploads, _ := reader.(uploadedPreviewReader)
	admin.GET(previewsPath+":id", skillPreviewHandler(previews, uploads))
	if manuals, ok := reader.(workbenchManualReader); ok {
		admin.GET("/skill-catalog/:id", func(c *gin.Context) {
			items, err := manuals.WorkbenchManuals(c.Request.Context(), c.Param("id"))
			if err != nil {
				skillWorkbenchError(c, err)
				return
			}
			for i := range items {
				items[i].Editable = false
			}
			c.JSON(http.StatusOK, gin.H{"items": items})
		})
	}
}

func skillWorkbenchError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, skills.ErrManualMissing):
		authError(c, 404, "NOT_FOUND", "Skill 或样图不存在")
	case errors.Is(err, skills.ErrInvalidManual):
		authError(c, 422, "INVALID_INPUT", "Skill 请求参数无效")
	default:
		authError(c, 500, "INTERNAL_ERROR", "Skill 工作台暂不可用")
	}
}

type skillRunReader interface {
	ListSkillRuns(context.Context, string, int, int) ([]skills.SkillRun, bool, error)
}

func registerSkillRunRoutes(admin *gin.RouterGroup, reader skillRunReader) {
	admin.GET("/skill-runs", func(c *gin.Context) {
		limit, offset, ok := pagination(c)
		if !ok {
			return
		}
		items, more, err := reader.ListSkillRuns(c.Request.Context(), c.Query("stage"), limit, offset)
		if errors.Is(err, skills.ErrInvalidManual) {
			authError(c, 422, "INVALID_INPUT", "无效的 Skill 阶段或分页参数")
			return
		}
		if err != nil {
			authError(c, 500, "INTERNAL_ERROR", "Skill 调用记录暂不可用")
			return
		}
		c.JSON(200, gin.H{"items": items, "has_more": more})
	})
}
