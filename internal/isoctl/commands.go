// Package isoctl is the command-line client. Its commands are the operations in the description of
// the API, so that it can do what that can and nothing else.
package isoctl

import (
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"

	description "github.com/splittingatom/isotope/docs/api"
)

// shape is the part of a schema that matters here.
type shape struct {
	Ref         string            `json:"$ref"`
	Type        any               `json:"type"`
	Description string            `json:"description"`
	Enum        []any             `json:"enum"`
	Properties  map[string]*shape `json:"properties"`
	Items       *shape            `json:"items"`
	WriteOnly   bool              `json:"writeOnly"`
}

type operation struct {
	ID         string `json:"operationId"`
	Summary    string `json:"summary"`
	Parameters []struct {
		Name, In, Description string
		Schema                shape
	} `json:"parameters"`
	RequestBody *struct {
		Content map[string]struct{ Schema *shape } `json:"content"`
	} `json:"requestBody"`
}

// field is something that a command can be given, by --name.
type field struct {
	name, about, kind string
	options           []string
	many, query       bool
}

// command is one operation of the API.
type command struct {
	name, method, path, about string
	arguments                 []string
	fields                    []field
	body                      bool
}

// Commands are all there are, by name.
func commands() ([]command, error) {
	var api struct {
		Paths      map[string]map[string]operation
		Components struct{ Schemas map[string]*shape }
	}
	if err := yaml.Unmarshal(description.OpenAPI, &api); err != nil {
		return nil, fmt.Errorf("the description of the API: %w", err)
	}
	var all []command
	for path, methods := range api.Paths {
		for method, o := range methods {
			c := command{name: o.ID, method: strings.ToUpper(method), path: path, about: o.Summary}
			// In the order of the path.
			for part := range strings.SplitSeq(path, "/") {
				if name, ok := strings.CutPrefix(part, "{"); ok {
					c.arguments = append(c.arguments, strings.TrimSuffix(name, "}"))
				}
			}
			for _, p := range o.Parameters {
				if p.In == "query" {
					c.fields = append(c.fields, fieldOf(p.Name, p.Description, &p.Schema, true))
				}
			}
			if o.RequestBody != nil {
				c.body = true
				c.fields = append(c.fields, fieldsOf(api.Components.Schemas, o.RequestBody.Content["application/json"].Schema, "")...)
			}
			slices.SortFunc(c.fields, func(a, b field) int { return strings.Compare(a.name, b.name) })
			all = append(all, c)
		}
	}
	slices.SortFunc(all, func(a, b command) int { return strings.Compare(a.name, b.name) })
	return all, nil
}

func whole(schemas map[string]*shape, s *shape) *shape {
	if s == nil {
		return &shape{}
	}
	if name, ok := strings.CutPrefix(s.Ref, "#/components/schemas/"); ok && schemas[name] != nil {
		return schemas[name]
	}
	return s
}

// fieldsOf are those of a body, with the names of nested ones as in postgres.version.
func fieldsOf(schemas map[string]*shape, s *shape, under string) (out []field) {
	for name, of := range whole(schemas, s).Properties {
		full := whole(schemas, of)
		switch {
		case name == "$schema" || full.WriteOnly: // A list of processes would show a key.
		case len(full.Properties) > 0:
			out = append(out, fieldsOf(schemas, full, under+name+".")...)
		default:
			f := fieldOf(under+name, of.Description, full, false)
			if f.many && kindOf(whole(schemas, full.Items)) != "string" {
				f.many, f.kind = false, "json"
			}
			out = append(out, f)
		}
	}
	return out
}

func fieldOf(name, about string, s *shape, query bool) field {
	f := field{name: name, about: about, kind: kindOf(s), query: query}
	if f.kind == "array" {
		f.many, f.kind = true, "string"
	}
	for _, option := range s.Enum {
		f.options = append(f.options, fmt.Sprint(option))
	}
	return f
}

// kindOf is string, integer, number, boolean, array or, for what a flag cannot say otherwise, json.
func kindOf(s *shape) string {
	kind, _ := s.Type.(string)
	if several, ok := s.Type.([]any); ok { // As in [string, "null"].
		for _, one := range several {
			if one != "null" {
				kind = fmt.Sprint(one)
			}
		}
	}
	if kind == "object" || kind == "" {
		return "json"
	}
	return kind
}
