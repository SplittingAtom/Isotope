// Command isotope-api is the REST API, the only writer of Isotope resources for users and agents.
package main

import (
	"os"

	"github.com/splittingatom/isotope/internal/process"
)

func main() {
	os.Exit(process.Main("isotope-api", process.Binary{}))
}
