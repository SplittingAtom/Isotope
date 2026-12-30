// Command isotope-mcp offers the API to agents as MCP tools.
package main

import (
	"os"

	"github.com/splittingatom/isotope/internal/process"
)

func main() {
	os.Exit(process.Main("isotope-mcp", process.Binary{}))
}
