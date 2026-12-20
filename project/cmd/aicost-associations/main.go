// aicost-associations derives model request associations or template baselines
// from a saved raw catalog.
// Input and output are operator-only. No network or database access is performed.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
)

type modelBaseline struct {
	ModelID    string                          `json:"model_id"`
	Suggestion modeltemplate.CatalogSuggestion `json:"suggestion"`
}

type baselineReport struct {
	SnapshotID     string          `json:"snapshot_id"`
	CatalogVersion string          `json:"catalog_version"`
	ParserVersion  string          `json:"parser_version"`
	Models         []modelBaseline `json:"models"`
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if err == flag.ErrHelp {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, input io.Reader, output, diagnostics io.Writer) error {
	flags := flag.NewFlagSet("aicost-associations", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	baselines := flags.Bool("baselines", false, "export operator template baselines instead of request associations")
	snapshotID := flags.String("snapshot-id", "", "snapshot ID to include in a baseline export (required with -baselines)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments; provide the raw catalog on stdin")
	}
	if *baselines && strings.TrimSpace(*snapshotID) == "" {
		return fmt.Errorf("-snapshot-id is required with -baselines")
	}
	if !*baselines && *snapshotID != "" {
		return fmt.Errorf("-snapshot-id requires -baselines")
	}
	raw, err := io.ReadAll(io.LimitReader(input, models.MaxCatalogBytes+1))
	if err != nil {
		return invalidCatalog()
	}
	snapshot, err := models.ImportAICostSnapshot(raw, "association-export", time.Now())
	if err != nil {
		return invalidCatalog()
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if !*baselines {
		return encoder.Encode(snapshot.RequestAssociations)
	}
	report, err := buildBaselineReport(*snapshotID, snapshot)
	if err != nil {
		return err
	}
	return encoder.Encode(report)
}

func buildBaselineReport(snapshotID string, snapshot models.Snapshot) (baselineReport, error) {
	report := baselineReport{
		SnapshotID:     snapshotID,
		CatalogVersion: snapshot.RequestAssociations.CatalogVersion,
		ParserVersion:  snapshot.RequestAssociations.ParserVersion,
		Models:         make([]modelBaseline, 0, len(snapshot.Models)),
	}
	for _, id := range slices.Sorted(maps.Keys(snapshot.Models)) {
		suggestion, err := modeltemplate.SuggestFromSnapshot(snapshotID, id, snapshot)
		if err != nil {
			return baselineReport{}, fmt.Errorf("baseline export failed for model %q: %w", id, err)
		}
		report.Models = append(report.Models, modelBaseline{ModelID: id, Suggestion: suggestion})
	}
	return report, nil
}

func invalidCatalog() error {
	return fmt.Errorf("association export failed; provide a valid raw AICost catalog on stdin")
}
