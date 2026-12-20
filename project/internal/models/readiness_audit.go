package models

import (
	"encoding/json"
	"slices"
	"sort"

	"ai-drama-studio-server/internal/pricing"
)

type CatalogReadiness struct {
	ID              string
	Category        string
	EndpointTags    []string
	Unit            pricing.Unit
	Visible         bool
	ConfiguredPath  bool
	AdvertisedModes []string
	ConfiguredModes []string
	Groups          []string
	MissingGroups   []string
	Issues          []string
}

// AuditCatalogReadiness uses the same price and activation validators used by
// the app, without modifying an offering or contacting a billable endpoint.
// ConfiguredPath does not assert availability or successful upstream dispatch.
func AuditCatalogReadiness(raw []byte, visibleIDs []string, pointsPerUSD string, quotaPerUSD uint64) ([]CatalogReadiness, error) {
	data, err := decodeAICostCatalogData(raw)
	if err != nil {
		return nil, err
	}
	visible := map[string]bool{}
	for _, id := range visibleIDs {
		visible[id] = true
	}
	rows := make([]CatalogReadiness, 0, len(data.Models))
	for _, model := range data.Models {
		var spec aicostModelSpec
		if json.Unmarshal(model, &spec) != nil || spec.ID == "" {
			return nil, ErrCatalogInput
		}
		row := CatalogReadiness{ID: spec.ID, Category: spec.catalogType(), EndpointTags: spec.EndpointTypes, Unit: spec.billingUnit(), Visible: visible[spec.ID]}
		delete(visible, spec.ID)
		if !row.Visible {
			row.Issues = append(row.Issues, "当前主令牌模型列表未返回")
		}
		if row.Category != spec.declaredCatalogType() {
			row.Issues = append(row.Issues, "目录类型与展示分类不一致")
		}
		channels, _ := aicostChannelPrices(model, spec.EnabledGroups, quotaPerUSD)
		for _, c := range channels {
			row.Groups = append(row.Groups, c.Group)
		}
		for _, group := range spec.EnabledGroups {
			if group != "auto" && !slices.Contains(row.Groups, group) {
				row.MissingGroups = append(row.MissingGroups, group)
			}
		}
		row.AdvertisedModes = spec.catalogModes()
		configured, issue := catalogModeReadiness(spec, model, pointsPerUSD, quotaPerUSD)
		row.ConfiguredModes = configured
		row.ConfiguredPath = issue == ""
		if issue != "" {
			row.Issues = append(row.Issues, issue)
		} else {
			for _, mode := range row.AdvertisedModes {
				if !slices.Contains(configured, mode) {
					row.Issues = append(row.Issues, "该能力尚未接通："+mode)
				}
			}
		}
		if len(row.MissingGroups) > 0 {
			row.Issues = append(row.Issues, "部分声明分组缺可解析价格")
		}
		rows = append(rows, row)
	}
	for id := range visible {
		if visible[id] {
			rows = append(rows, CatalogReadiness{ID: id, Visible: true, Issues: []string{"令牌可见，但定价目录未返回模型，缺价格和能力契约"}})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows, nil
}

func (spec aicostModelSpec) catalogModes() []string {
	switch spec.catalogType() {
	case "language":
		return PublicModes("text", false)
	case "image":
		if spec.documentedGeminiImageWire() {
			return []string{"text_to_image", "image_to_image"}
		}
		var modes []string
		edit := slices.Contains(spec.EndpointTypes, "image-edit")
		if !edit || slices.Contains(spec.EndpointTypes, "image-generation") {
			modes = append(modes, "text_to_image")
		}
		if edit {
			modes = append(modes, "image_to_image")
		}
		return modes
	case "video":
		if VideoUpscaleResolution(spec.ID) != "" {
			return []string{videoUpscaleMode}
		}
		return PublicModes("video_generation", documentedSeedanceReferenceImage(spec.ID) || documentedWanReferenceImage(spec.ID) || spec.ID == "seedance2.5-full-720p" || spec.ID == "seedance-2.0-lec-720p")
	default:
		return nil
	}
}

func catalogModeReadiness(spec aicostModelSpec, raw json.RawMessage, points string, quota uint64) ([]string, string) {
	modes, _, issue := catalogAPIReadiness(spec, raw, points, quota)
	return modes, issue
}

func catalogAPIReadiness(spec aicostModelSpec, raw json.RawMessage, points string, quota uint64) ([]string, []APICapability, string) {
	billing := AICostBilling{MarkupPercent: "0", PointsPerUSD: points, QuotaPerUSD: quota}
	rule, group, err := billing.lowestPricingRule(raw, "1")
	if err != nil {
		return nil, nil, "没有可用的分组报价，暂时无法为用户计费。"
	}
	billing.Group = group
	source := PriceSource{Provider: "aicost", ModelID: spec.ID, Group: group, PriceMultiplier: "1", AICostBilling: &billing, Specification: raw}
	var configured []string
	var api []APICapability
	seen := make(map[string]bool)
	for _, mode := range spec.catalogModes() {
		capability := map[string]string{"text": "text", "text_to_image": "image_generation", "image_to_image": "image_edit", "text_to_video": "video_generation", "image_to_video": "video_generation", videoUpscaleMode: "video_generation"}[mode]
		_, constraints, _, _, _, err := activationConfiguration(capability, AICostPrimaryScope, source, rule)
		if err == nil && (mode != "image_to_video" || reviewedVideoReference(constraints)) {
			configured = append(configured, mode)
			if !seen[capability] {
				api = append(api, apiCapabilities(capability, constraints)...)
				seen[capability] = true
			}
		}
	}
	if len(configured) != 0 {
		return configured, api, ""
	}
	return nil, nil, activationSupportIssue(spec, rule.Unit)
}

func activationSupportIssue(spec aicostModelSpec, unit pricing.Unit) string {
	switch spec.catalogType() {
	case "image":
		if spec.documentedGeminiImageWire() {
			return "该型号支持 Gemini 原生图片接口，但当前目录的能力或计费配置无法用于发布。"
		}
		if slices.Contains(spec.EndpointTypes, "gemini") {
			return "尚未确认该型号可用的 Gemini 图片请求方式。"
		}
		return "上游把它登记成普通对话，但它实际生成图片；我们还没接入这款的生图请求。"
	case "video":
		switch spec.ID {
		case "kling-4.5-1080p":
			return "实测已进入视频任务接口，但上游拒绝该分辨率参数；未验证可用规格，暂不上架。"
		case "火山-超分-720p", "火山-超分-1080p":
			return "当前目录或价格与该型号的视频超分接口不匹配；需按源视频实际时长后付结算。"
		}
		if unit == pricing.Second {
			return "这款视频按秒收费，但尚未确认它使用的生成接口或请求参数。"
		}
		return "还没确认这款视频该用哪个接口提交、要传哪些参数。"
	case "language":
		return "这款的对话接口与平台当前接入的方式不同，暂时不能发送消息。"
	default:
		return "还未确认这款模型生成什么内容、怎样调用。"
	}
}
