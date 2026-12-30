// Command isotope-controller watches Isotope resources and runs Postgres through CloudNativePG.
package main

import (
	"os"

	"github.com/splittingatom/isotope/internal/process"
)

func main() {
	os.Exit(process.Main("isotope-controller", nil))
}
