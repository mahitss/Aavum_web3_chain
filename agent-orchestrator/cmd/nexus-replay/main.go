package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/nexus402/agent-orchestrator/pkg/replay"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: nexus-replay <receipt.json>")
		os.Exit(2)
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	report, err := replay.VerifyJSON(context.Background(), raw, os.Getenv("AEVUM_RPC_URL"))
	if err != nil {
		encoded, _ := json.Marshal(report)
		fmt.Fprintln(os.Stderr, string(encoded))
		os.Exit(1)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	if !report.Valid {
		os.Exit(1)
	}
}
