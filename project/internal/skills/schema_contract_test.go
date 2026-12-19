package skills

import (
	"os"
	"strings"
	"testing"
)

func TestCreateSkillInsertColumnsMatchValues(t *testing.T) {
	// Check the actual INSERT shape rather than unrelated substrings: a prior
	// change added a JSONB argument without adding its target column.
	start := strings.Index(createSkillSQL, "(")
	end := strings.Index(createSkillSQL, ")")
	if start < 0 || end <= start {
		t.Fatal("missing INSERT column list")
	}
	columns := strings.Split(createSkillSQL[start+1:end], ",")
	want := []string{"id", "name", "category", "purpose", "routing_tags", "applicable_models", "applicable_capabilities", "status", "created_by", "updated_by", "published_at"}
	if strings.Join(columns, ",") != strings.Join(want, ",") {
		t.Fatalf("Skill INSERT targets %v, want %v", columns, want)
	}
	if !strings.Contains(createSkillSQL, "VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7::jsonb,$8::varchar,$9,$9,CASE WHEN $8::varchar='published'") {
		t.Fatal("Skill INSERT values do not align with model/capability/status/operator columns")
	}
}

func TestCapabilityColumnHasAdditiveMigration(t *testing.T) {
	initial, err := os.ReadFile("../../migrations/000001_initial_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(initial), "applicable_capabilities") {
		t.Fatal("do not retrofit capability column into already-applied migration 1")
	}
	data, err := os.ReadFile("../../migrations/000005_skill_capabilities.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, clause := range []string{
		"ALTER TABLE public.skills", "ADD COLUMN applicable_capabilities jsonb NOT NULL DEFAULT '[]'::jsonb",
		"jsonb_typeof(applicable_capabilities) = 'array'", "applicable_capabilities <@",
		`["text","image_generation","image_edit","video_generation"]`,
	} {
		if !strings.Contains(string(data), clause) {
			t.Errorf("capability migration missing %q", clause)
		}
	}
}
