// Package description holds the description of Isotope's API.
package description

import _ "embed"

// OpenAPI is the description, in YAML.
//
//go:embed openapi.yaml
var OpenAPI []byte
