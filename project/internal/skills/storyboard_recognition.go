package skills

import (
	"regexp"
	"strings"
)

// Match short clauses instead of combining unrelated words from the episode.
// Categories are a closed vocabulary; no screenplay text enters the receipt.
var storyboardWeaponEvidence = []struct {
	kind string
	use  *regexp.Regexp
}{
	{"sword", regexp.MustCompile(`挥剑|拔剑|御剑|剑气.{0,8}(刺|劈|斩|逼退|撞)|(?:以剑|用剑|持剑).{0,8}(刺|劈|斩|挡|格|挥)|剑.{0,4}(刺中|劈开|斩向|挡下)`)},
	{"blade", regexp.MustCompile(`挥刀|拔刀|持刀.{0,8}(劈|砍|斩)|刀.{0,4}(劈开|砍向|斩向)`)},
	{"spear", regexp.MustCompile(`(?:木矛|长矛|长枪|画戟).{0,8}(刺|挑|扫|截住)|(?:挥|挺)(?:矛|长枪|画戟)`)},
	{"bow", regexp.MustCompile(`射出.{0,6}箭|放箭|射箭|挽弓.{0,8}射|弓弦.{0,8}(箭离弦|射出)`)},
}

var storyboardFormation = regexp.MustCompile(`破阵|布阵|阵眼.{0,8}(亮起|破碎)|灵力.{0,12}(汇入|催向).{0,10}(大阵|阵壁)`)
var storyboardCombatAction = regexp.MustCompile(`交锋|打斗|厮杀|围攻|格挡|出拳|踢向|剑气`)

func recognizeStoryboard(text string) SkillRecognition {
	result := SkillRecognition{Evaluated: true}
	seen := make(map[string]bool)
	for _, clause := range strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("\n\r。！？；，、：,.!?;:", r)
	}) {
		if storyboardFormation.MatchString(clause) {
			result.FormationHint = true
		}
		if storyboardCombatAction.MatchString(clause) {
			result.CombatHint = true
		}
		for _, rule := range storyboardWeaponEvidence {
			if seen[rule.kind] || rule.kind == "bow" && (strings.Contains(clause, "没有放箭") || strings.Contains(clause, "未放箭")) {
				continue
			}
			if rule.use.MatchString(clause) {
				seen[rule.kind] = true
				result.WeaponKinds = append(result.WeaponKinds, rule.kind)
			}
		}
	}
	result.CombatHint = result.CombatHint || result.FormationHint || len(result.WeaponKinds) > 0
	return result
}
