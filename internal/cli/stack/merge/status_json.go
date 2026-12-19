package merge

import (
	"encoding/json"
	"fmt"

	"github.com/getstackit/stackit/internal/mergestatus"
	"github.com/getstackit/stackit/internal/output"
)

func printMergeStatusJSON(out output.Output, report mergestatus.Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("json marshal: %w", err)
	}
	out.Print(string(data) + "\n")
	return nil
}
