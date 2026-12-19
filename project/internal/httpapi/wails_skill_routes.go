package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"ai-drama-studio-server/internal/skills"
	"github.com/gin-gonic/gin"
)

type wailsSkillCatalog interface {
	WailsOptions(context.Context, string) ([]skills.WailsOption, error)
}

type wailsSkillPreviews interface {
	Has(string) bool
	Get(string) (skills.WailsPreview, bool)
}

func registerWailsSkillRoutes(group *gin.RouterGroup, catalog wailsSkillCatalog, previews wailsSkillPreviews) {
	group.GET("/skills/stages", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"items": skills.WailsStages()})
	})
	group.GET("/skills/options", func(c *gin.Context) {
		items, err := catalog.WailsOptions(c.Request.Context(), c.Query("stage"))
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
				items[i].PreviewURL = group.BasePath() + "/skills/previews/" + items[i].ID
			}
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	uploads, _ := catalog.(uploadedPreviewReader)
	group.GET("/skills/previews/:id", skillPreviewHandler(previews, uploads))
}

type uploadedPreviewReader interface {
	UploadedSkillPreview(context.Context, string) (skills.WailsPreview, error)
}

func skillPreviewHandler(previews wailsSkillPreviews, uploads uploadedPreviewReader) gin.HandlerFunc {
	return func(c *gin.Context) {
		asset, ok := previews.Get(c.Param("id"))
		if !ok && uploads != nil {
			var err error
			asset, err = uploads.UploadedSkillPreview(c.Request.Context(), c.Param("id"))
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
}

type workbenchCatalogReader interface {
	WorkbenchCatalog(context.Context) ([]skills.WorkbenchCategory, error)
}

type workbenchActions interface {
	uploadedPreviewReader
	WorkbenchManuals(context.Context, string) ([]skills.WorkbenchManual, error)
	CreateWorkbenchUpload(context.Context, string, skills.WorkbenchUpload) (string, error)
	DeleteWorkbenchUpload(context.Context, string, string) error
	EditWorkbenchSkill(context.Context, string, string, skills.WorkbenchEdit) error
	SaveWorkbenchManual(context.Context, string, string, skills.WorkbenchManualEdit) error
}

func registerSkillWorkbenchCatalog(admin *gin.RouterGroup, reader workbenchCatalogReader, previews wailsSkillPreviews) {
	admin.GET("/skill-catalog", func(c *gin.Context) {
		categories, err := reader.WorkbenchCatalog(c.Request.Context())
		if err != nil {
			authError(c, 500, "INTERNAL_ERROR", "Skill 分类目录暂不可用")
			return
		}
		for i := range categories {
			for j := range categories[i].Items {
				item := &categories[i].Items[j]
				if previews.Has(item.ID) || item.HasUploadedPreview() {
					item.PreviewURL = admin.BasePath() + "/skill-catalog/previews/" + item.ID
				}
			}
		}
		c.JSON(http.StatusOK, gin.H{"categories": categories})
	})
	actions, _ := reader.(workbenchActions)
	admin.GET("/skill-catalog/previews/:id", skillPreviewHandler(previews, actions))
	if actions == nil {
		return
	}
	admin.GET("/skill-catalog/:id", func(c *gin.Context) {
		items, err := actions.WorkbenchManuals(c.Request.Context(), c.Param("id"))
		if err != nil {
			skillWorkbenchError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	admin.PUT("/skill-catalog/:id/manual", func(c *gin.Context) {
		var input skills.WorkbenchManualEdit
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 6*skills.MaxManualBytes+4096))
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
			skillWorkbenchError(c, skills.ErrInvalidManual)
			return
		}
		if err := actions.SaveWorkbenchManual(c.Request.Context(), OperatorID(c), c.Param("id"), input); err != nil {
			skillWorkbenchError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	admin.POST("/skill-catalog", func(c *gin.Context) {
		input, ok := readWorkbenchUpload(c)
		if !ok {
			return
		}
		id, err := actions.CreateWorkbenchUpload(c.Request.Context(), OperatorID(c), input)
		if err != nil {
			skillWorkbenchError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"id": id})
	})
	admin.PATCH("/skill-catalog/:id", func(c *gin.Context) {
		var input skills.WorkbenchEdit
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || len(input.Stages) == 0 {
			skillWorkbenchError(c, skills.ErrInvalidManual)
			return
		}
		if err := actions.EditWorkbenchSkill(c.Request.Context(), OperatorID(c), c.Param("id"), input); err != nil {
			skillWorkbenchError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	admin.DELETE("/skill-catalog/:id", func(c *gin.Context) {
		if err := actions.DeleteWorkbenchUpload(c.Request.Context(), OperatorID(c), c.Param("id")); err != nil {
			skillWorkbenchError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}

func readWorkbenchUpload(c *gin.Context) (skills.WorkbenchUpload, bool) {
	const maxWire = 13 << 20
	var raw struct {
		Kind       string          `json:"kind"`
		Label      string          `json:"label"`
		Suggestion string          `json:"suggestion"`
		Markdown   string          `json:"markdown"`
		Preview    []byte          `json:"preview_base64"`
		Stages     json.RawMessage `json:"stages"`
	}
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxWire))
	d.DisallowUnknownFields()
	err := d.Decode(&raw)
	if err == nil {
		err = d.Decode(new(any))
		if err == io.EOF {
			var stages []string
			if raw.Stages != nil && (json.Unmarshal(raw.Stages, &stages) != nil || len(stages) == 0) {
				skillWorkbenchError(c, skills.ErrInvalidManual)
				return skills.WorkbenchUpload{}, false
			}
			return skills.WorkbenchUpload{Kind: raw.Kind, Label: raw.Label, Suggestion: raw.Suggestion, Markdown: raw.Markdown, Preview: raw.Preview, Stages: stages}, true
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		authError(c, 413, "PAYLOAD_TOO_LARGE", "上传内容超过大小限制")
	} else {
		skillWorkbenchError(c, skills.ErrInvalidManual)
	}
	return skills.WorkbenchUpload{}, false
}

func skillWorkbenchError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, skills.ErrManualMissing):
		authError(c, 404, "NOT_FOUND", "Skill 或样图不存在")
	case errors.Is(err, skills.ErrInvalidManual):
		authError(c, 422, "INVALID_INPUT", "检查分类、适用功能、名称、使用场景、Markdown 和 PNG/JPEG 样图")
	case errors.Is(err, skills.ErrBuiltinSkill):
		authError(c, 409, "BUILTIN_SKILL", "内置 Skill 不可删除")
	case errors.Is(err, skills.ErrSkillNameExists):
		authError(c, 409, "SKILL_NAME_EXISTS", "同分类已有同名 Skill")
	case errors.Is(err, skills.ErrSkillNotEditable):
		authError(c, 409, "SKILL_NOT_EDITABLE", "固定流程规则不可编辑")
	case errors.Is(err, skills.ErrRevisionConflict):
		authError(c, 409, "CONFLICT", "手册已被修改或移除，请读取最新版本后再保存")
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
