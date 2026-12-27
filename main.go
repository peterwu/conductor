// Conductor is a local provider for opencode that lets a read-only
// orchestrator model direct DeepSeek workers.
//
// See docs/DESIGN.md for the full design.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "conductor: not implemented yet; see docs/DESIGN.md")
	os.Exit(2)
}