package main

import "testing"

func TestExplicitConnection(t *testing.T) {
	for _, dsn := range []string{
		"postgresql://reader@db.example:5432/studio?sslmode=verify-full",
		"postgresql://reader@/studio?host=%2Ftmp%2Ffixture&port=59744&sslmode=disable",
	} {
		cfg, err := config(dsn, "studio", "reader")
		if err != nil || cfg.RuntimeParams["default_transaction_read_only"] != "on" {
			t.Fatalf("explicit configuration rejected: %v", err)
		}
	}
	for _, dsn := range []string{
		"postgresql://reader@db.example/studio?sslmode=verify-full",
		"postgresql://reader@db.example:5432/studio?sslmode=require",
		"postgresql://reader@db.example:5432/studio?sslmode=verify-full&host=other.example",
		"postgresql://reader@db.example:5432/studio?sslmode=verify-full&options=test",
		"postgresql://reader@db.example:5432,other.example:5432/studio?sslmode=verify-full",
		"postgresql://reader:synthetic-password@db.example:5432/unknown?sslmode=verify-full",
		"postgresql://writer@db.example:5432/studio?sslmode=verify-full",
		"postgresql://reader@/studio?sslmode=disable",
	} {
		if cfg, err := config(dsn, "studio", "reader"); cfg != nil || err == nil {
			t.Fatal("ambiguous or unverified connection accepted")
		}
	}
}
