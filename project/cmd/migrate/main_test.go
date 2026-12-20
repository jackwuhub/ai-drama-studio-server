package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMigrations(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "000002_second.sql"), []byte("SELECT 2;"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "000001_first.sql"), []byte("SELECT 1;"), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := loadMigrations(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].version != 1 || items[1].version != 2 || len(items[0].sha256) != 64 {
		t.Fatalf("unexpected migrations: %+v", items)
	}
}

func TestLoadMigrationsRejectsInvalidName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "invalid.sql"), []byte("SELECT 1;"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadMigrations(dir); err == nil {
		t.Fatal("expected invalid filename error")
	}
}

func TestRepositoryMigrationNumbersAreUnique(t *testing.T) {
	if _, err := loadMigrations("../../migrations"); err != nil {
		t.Fatal(err)
	}
}

func TestCanonicalMigrationIgnoresEmbeddedChecksum(t *testing.T) {
	a := canonicalMigration([]byte("VALUES (1, 'initial_schema', '" + strings.Repeat("a", 64) + "');"))
	b := canonicalMigration([]byte("VALUES (1, 'initial_schema', '" + strings.Repeat("b", 64) + "');"))
	if string(a) != string(b) {
		t.Fatal("embedded checksum must not change migration digest")
	}
}
