package models

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func xiaoxiaoVideoSelections(c xiao.VideoContract, fields []xiaoxiaoParameter) (map[string]pricing.ParameterSpec, []pricing.ParameterPairRule, bool) {
	if !c.Valid() {
		return nil, nil, false
	}
	resolutions := slices.Sorted(maps.Keys(c.Resolutions))
	var minimum, maximum uint64 = ^uint64(0), 0
	for _, bounds := range c.Resolutions {
		minimum, maximum = min(minimum, bounds.Minimum), max(maximum, bounds.Maximum)
	}
	seconds := pricing.ParameterSpec{Minimum: minimum, Maximum: maximum}
	if c.DefaultSeconds != 0 {
		seconds.Default = strconv.FormatUint(c.DefaultSeconds, 10)
	}
	params := map[string]pricing.ParameterSpec{
		"count":        seconds,
		"resolution":   {Values: resolutions, Default: c.DefaultResolution},
		"aspect_ratio": {Values: c.AspectRatios, Default: c.DefaultAspectRatio, Optional: len(c.ResolutionAspectRatios) == 0},
	}
	seen := map[string]bool{}
	for _, f := range fields {
		if seen[f.Name] {
			return nil, nil, false
		}
		seen[f.Name] = true
		hasBounds := f.Minimum != nil || f.Maximum != nil || f.Step != nil || len(f.AllowedValues) != 0
		switch f.Name {
		case "prompt":
			if f.Type != "text" || len(f.Options) != 0 || hasBounds {
				return nil, nil, false
			}
			if f.Default != nil {
				var prompt string
				if json.Unmarshal(f.Default, &prompt) != nil || !validXiaoxiaoVideoPrompt(prompt, c.PromptMaxRunes) {
					return nil, nil, false
				}
			}
		case "duration_seconds":
			if f.Type != "integer" || len(f.Options) != 0 {
				return nil, nil, false
			}
			spec, ok := xiaoxiaoDurationInRange(f, minimum, maximum)
			if !ok {
				return nil, nil, false
			}
			if f.Default == nil && !f.Required && spec.AcceptsNumber(c.DefaultSeconds) {
				spec.Default = seconds.Default
			}
			params["count"] = spec
		case "audio":
			// This is a dispatch setting, not a price dimension. Validate its
			// wire type when building the execution contract.
			if f.Type != "boolean" || len(f.Options) != 0 || hasBounds {
				return nil, nil, false
			}
			spec := pricing.ParameterSpec{Boolean: true, Optional: !f.Required && f.Default == nil}
			if f.Default != nil {
				var value bool
				if json.Unmarshal(f.Default, &value) != nil || string(f.Default) == "null" {
					return nil, nil, false
				}
				spec.Default = strconv.FormatBool(value)
			}
			params["audio"] = spec
		case "resolution", "aspect_ratio":
			if f.Type != "enum" || hasBounds || len(f.Options) == 0 {
				return nil, nil, false
			}
			options := f.Options
			if f.Name == "resolution" {
				// Older templates may contain both 720P and 720p. Resolution
				// labels are case-insensitive in the catalog and on the wire.
				options = nil
				for _, option := range f.Options {
					option = strings.ToLower(option)
					if !slices.Contains(options, option) {
						options = append(options, option)
					}
				}
			}
			spec := pricing.ParameterSpec{Values: options, Optional: f.Name == "aspect_ratio" && !f.Required && len(c.ResolutionAspectRatios) == 0}
			allowed := params[f.Name]
			for i, value := range spec.Values {
				if !slices.Contains(allowed.Values, value) || slices.Contains(spec.Values[:i], value) {
					return nil, nil, false
				}
			}
			if f.Default != nil {
				if json.Unmarshal(f.Default, &spec.Default) != nil {
					return nil, nil, false
				}
				if f.Name == "resolution" {
					spec.Default = strings.ToLower(spec.Default)
				}
				if !slices.Contains(spec.Values, spec.Default) {
					return nil, nil, false
				}
			} else if f.Name == "resolution" && len(spec.Values) == 1 {
				spec.Default = spec.Values[0]
			} else if !f.Required && slices.Contains(spec.Values, allowed.Default) {
				spec.Default = allowed.Default
			}
			params[f.Name] = spec
		default:
			return nil, nil, false
		}
	}
	chooseResolution := params["resolution"]
	count := params["count"]
	var matching [][2]string
	eligibleSeconds := make(map[uint64]bool)
	var largest uint64
	allOptions := true
	for _, r := range chooseResolution.Values {
		found := false
		for n := count.Minimum; n <= count.Maximum; n++ {
			if count.AcceptsNumber(n) {
				if c.OptionsValid(n, r, "") {
					matching = append(matching, [2]string{r, strconv.FormatUint(n, 10)})
					eligibleSeconds[n] = true
					largest = max(largest, n)
					found = true
				} else {
					allOptions = false
				}
			}
		}
		if !found || count.Default != "" && !c.OptionsValid(videoUint(count.Default), r, "") {
			return nil, nil, false
		}
	}
	// A global maximum only needs to include pairs that can actually be used.
	if len(count.Numbers) > 0 {
		for _, n := range count.Numbers {
			if !eligibleSeconds[n] {
				return nil, nil, false // Explicitly selected choices cannot silently disappear.
			}
		}
	} else if largest != count.Maximum {
		count.Maximum = largest
		params["count"] = count
	}
	var rules []pricing.ParameterPairRule
	if !allOptions {
		rules = append(rules, pricing.ParameterPairRule{Fields: [2]string{"resolution", "count"}, Pairs: matching})
	}
	if len(c.ResolutionAspectRatios) != 0 {
		var pairs [][2]string
		aspects := params["aspect_ratio"]
		for _, resolution := range chooseResolution.Values {
			if !c.AspectAllowed(resolution, aspects.Default) {
				return nil, nil, false
			}
			before := len(pairs)
			for _, aspect := range aspects.Values {
				if c.AspectAllowed(resolution, aspect) {
					pairs = append(pairs, [2]string{resolution, aspect})
				}
			}
			if len(pairs) == before {
				return nil, nil, false
			}
		}
		if len(pairs) != len(chooseResolution.Values)*len(aspects.Values) {
			rules = append(rules, pricing.ParameterPairRule{Fields: [2]string{"resolution", "aspect_ratio"}, Pairs: pairs})
		}
	}
	for _, rule := range rules {
		if !rule.Valid(params) {
			return nil, nil, false
		}
	}
	return params, rules, true
}

func validXiaoxiaoVideoPrompt(prompt string, maximum int) bool {
	return utf8.ValidString(prompt) && utf8.RuneCountInString(prompt) <= maximum && strings.TrimSpace(prompt) != "" && !strings.ContainsRune(prompt, 0)
}

func xiaoxiaoFixedVideoConstraints(raw []byte) bool {
	var c struct {
		Video xiao.VideoContract `json:"xiaoxiao_video_contract"`
	}
	return json.Unmarshal(raw, &c) == nil && c.Video.Valid() &&
		(c.Video.Model != xiao.LegacyVideoModel || c.Video.PromptOnly || c.Video.FramesOnly)
}

func xiaoxiaoVideoPricingFields(raw []byte) []xiaoxiaoParameter {
	var doc struct {
		Capabilities []struct{ Parameters []xiaoxiaoParameter } `json:"capabilities"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Capabilities) != 1 {
		return nil
	}
	// Resolution selects a catalog tariff. Duration, aspect ratio, prompt
	// and switches belong to execution validation and cannot change whether
	// the catalog price is comparable.
	var fields []xiaoxiaoParameter
	for _, field := range doc.Capabilities[0].Parameters {
		if field.Name == "resolution" {
			fields = append(fields, field)
		}
	}
	return fields
}

func xiaoxiaoVideoPriceSelections(c xiao.VideoContract, raw []byte) (map[string]pricing.ParameterSpec, []pricing.ParameterPairRule, bool) {
	// A request-priced contract has one rate regardless of resolution.
	// Execution still validates the selected resolution independently.
	var fields []xiaoxiaoParameter
	if c.BillingUnit == pricing.Second {
		fields = xiaoxiaoVideoPricingFields(raw)
	}
	return xiaoxiaoVideoSelections(c, fields)
}

func xiaoxiaoFixedVideoBase(spec []byte, evidence XiaoxiaoPriceEvidence) *pricing.Rule {
	if evidence.VideoContract == nil || !evidence.VideoContract.Valid() || evidence.Protocol != "openai_videos" || evidence.ExecutionProtocol != evidence.Protocol ||
		evidence.Protocol != xiaoxiaoStoredRequestProtocol(spec) || !xiaoxiaoHasExecutablePrice(evidence) {
		return nil
	}
	c := *evidence.VideoContract
	params, _, ok := xiaoxiaoVideoPriceSelections(c, spec)
	if !ok {
		return nil
	}
	if evidence.BaseRule != nil && evidence.BaseRule.Unit == c.BillingUnit {
		return evidence.BaseRule
	}
	if c.BillingUnit != pricing.Second || evidence.Basis != XiaoxiaoBasisVideoOutputSeconds {
		return nil
	}
	var amount string
	for _, resolution := range params["resolution"].Values {
		idx := slices.IndexFunc(evidence.ResolutionRates, func(r XiaoxiaoResolutionRate) bool { return r.Resolution == resolution })
		if idx == -1 || amount != "" && amount != evidence.ResolutionRates[idx].PerSecond {
			return nil
		}
		amount = evidence.ResolutionRates[idx].PerSecond
	}
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: amount}
	if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
		return nil
	}
	return &rule
}
