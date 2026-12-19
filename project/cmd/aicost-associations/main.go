// aicost-associations derives model request associations from a saved raw catalog.
// Input and output are operator-only. No network or database access is performed.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"ai-drama-studio-server/internal/models"
)

func main() {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, models.MaxCatalogBytes+1))
	if err != nil {
		fail()
	}
	snapshot, err := models.ImportAICostSnapshot(raw, "association-export", time.Now())
	if err != nil {
		fail()
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if encoder.Encode(snapshot.RequestAssociations) != nil {
		fail()
	}
}
func fail() {
	fmt.Fprintln(os.Stderr, "association export failed; provide a valid raw AICost catalog on stdin")
	os.Exit(1)
}
