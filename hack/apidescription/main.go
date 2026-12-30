// Command apidescription writes the OpenAPI description of the API to a file. Run it with
// make generate; CI fails when the file differs from what the server says.
package main

import (
	"fmt"
	"os"

	"github.com/splittingatom/isotope/internal/api"
)

func main() {
	description, err := api.Description()
	if err == nil {
		err = os.WriteFile(os.Args[1], description, 0o600)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
