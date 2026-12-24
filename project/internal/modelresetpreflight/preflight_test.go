package modelresetpreflight

import (
	"slices"
	"testing"
)

func TestOrderNeverAddsPreservedChildren(t *testing.T) {
	tables := []string{"price", "queue", "job"}
	edges := []ForeignKey{
		{Child: "queue", Parent: "job"},
		{Child: "job", Parent: "price"},
		{Child: "job", Parent: "price"}, // multiple independent keys over the same pair
		{Child: "wallet", Parent: "job", External: true},
	}
	if got, ok := order(tables, edges); !ok || !slices.Equal(got, []string{"queue", "job", "price"}) {
		t.Fatalf("wrong order: %v, %v", got, ok)
	}
	if _, ok := order(tables, append(edges, ForeignKey{Child: "price", Parent: "queue"})); ok {
		t.Fatal("cyclic deletion inventory accepted")
	}
}

func TestUnsupportedMigrationSequences(t *testing.T) {
	versions := make([]int32, 100)
	for i := range versions {
		versions[i] = int32(i + 1)
	}
	if !supportedMigrations(versions) {
		t.Fatal("migration baseline rejected")
	}
	if supportedMigrations(versions[:99]) || supportedMigrations(append(versions, 102)) {
		t.Fatal("incomplete or noncontiguous migration history accepted")
	}
}
