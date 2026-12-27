// aicost-candidates fetches a read-only, credential-scoped candidate report.
// It never opens a database or calls a generation or billing endpoint.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicostcatalog"
)

type catalogReader interface {
	FetchModelIDs(context.Context) ([]string, error)
	FetchCatalog(context.Context) ([]byte, error)
}

func run(ctx context.Context, source catalogReader, out io.Writer, now time.Time) error {
	ids, err := source.FetchModelIDs(ctx)
	if err != nil {
		return fmt.Errorf("visible model lookup failed: %w", err)
	}
	catalog, err := source.FetchCatalog(ctx)
	if err != nil {
		return fmt.Errorf("distributor catalog lookup failed: %w", err)
	}
	utc := now.UTC()
	return writeReport(ids, catalog, out, "live_read_only", &utc)
}

func replaySnapshot(in io.Reader, out io.Writer) error {
	const limit = 3 << 20
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(raw) > limit {
		return fmt.Errorf("snapshot unavailable or exceeds size limit")
	}
	var snapshot struct {
		Visible []string        `json:"visible"`
		Catalog json.RawMessage `json:"catalog"`
	}
	if json.Unmarshal(raw, &snapshot) != nil || snapshot.Visible == nil {
		return fmt.Errorf("invalid offline candidate snapshot")
	}
	return writeReport(snapshot.Visible, snapshot.Catalog, out, "offline_snapshot", nil)
}

func writeReport(ids []string, catalog []byte, out io.Writer, source string, observedAt *time.Time) error {
	candidates, err := aicostcatalog.Build(ids, catalog)
	if err != nil {
		return fmt.Errorf("catalog validation failed: %w", err)
	}
	counts := map[aicostcatalog.Kind]int{
		aicostcatalog.KindText: 0, aicostcatalog.KindImage: 0,
		aicostcatalog.KindVideo: 0, aicostcatalog.KindUnknown: 0,
	}
	for _, row := range candidates {
		counts[row.Kind]++
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(struct {
		SchemaVersion int                        `json:"schema_version"`
		Source        string                     `json:"source"`
		ObservedAt    *time.Time                 `json:"observed_at,omitempty"`
		Counts        map[aicostcatalog.Kind]int `json:"counts"`
		Candidates    []aicostcatalog.Candidate  `json:"candidates"`
	}{1, source, observedAt, counts, candidates})
}

func main() {
	offline := flag.Bool("replay", false, "read a sanitized historical snapshot from stdin instead of contacting AICost (live mode reads AICOST_API_KEY)")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *offline {
		if err := replaySnapshot(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	client, err := aicost.NewClient(os.Getenv("AICOST_API_KEY"))
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		err = run(ctx, client, os.Stdout, time.Now())
	}
	if err != nil {
		// Errors from the client and classifier do not include raw upstream bodies.
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
