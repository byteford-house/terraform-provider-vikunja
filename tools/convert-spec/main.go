// Command convert-spec converts Vikunja's Swagger 2.0 document to OpenAPI 3
// and keeps only the operations this provider uses.
//
// Vikunja serves Swagger 2.0 at /api/v1/docs.json, which oapi-codegen cannot
// read, and its operations have no operationId. This tool:
//
//  1. converts the document with kin-openapi's openapi2conv,
//  2. keeps only the operations listed in operations below and gives each the
//     operationId listed there (so the generated client has stable names and
//     stays small),
//  3. moves the operations listed in methodFixups to the HTTP method the
//     server really serves,
//  4. writes the result as indented JSON with a trailing newline, so the
//     output is byte-for-byte reproducible.
//
// Usage: go run ./tools/convert-spec -in openapi/swagger.json -out openapi/openapi.json
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/getkin/kin-openapi/openapi2"
	"github.com/getkin/kin-openapi/openapi2conv"
	"github.com/getkin/kin-openapi/openapi3"
)

// operations is the allowlist of "METHOD /path" -> operationId. Add an entry
// when a resource needs another endpoint, then run `make generate`.
var operations = map[string]string{
	"POST /login":           "login",
	"GET /projects":         "listProjects",
	"PUT /projects":         "createProject",
	"GET /projects/{id}":    "getProject",
	"POST /projects/{id}":   "updateProject",
	"DELETE /projects/{id}": "deleteProject",

	"GET /projects/{project}/views":         "listProjectViews",
	"PUT /projects/{project}/views":         "createProjectView",
	"GET /projects/{project}/views/{id}":    "getProjectView",
	"POST /projects/{project}/views/{id}":   "updateProjectView",
	"DELETE /projects/{project}/views/{id}": "deleteProjectView",

	"GET /projects/{id}/views/{view}/buckets":                      "listBuckets",
	"PUT /projects/{id}/views/{view}/buckets":                      "createBucket",
	"POST /projects/{projectID}/views/{view}/buckets/{bucketID}":   "updateBucket",
	"DELETE /projects/{projectID}/views/{view}/buckets/{bucketID}": "deleteBucket",

	"GET /labels":         "listLabels",
	"PUT /labels":         "createLabel",
	"GET /labels/{id}":    "getLabel",
	"PUT /labels/{id}":    "updateLabel", // served as POST, see methodFixups
	"DELETE /labels/{id}": "deleteLabel",
}

// methodFixups lists allowlisted operations whose Swagger description names
// the wrong HTTP method. The operation is moved to the given method in the
// output. A fixed upstream spec makes the run fail on the entry, so it gets
// deleted.
//
//   - Vikunja v2.8.0 documents "Update a label" as PUT /labels/{id}, but its
//     router (pkg/routes/routes.go) only has POST /labels/:label for it; every
//     other update in the API is a POST as well.
var methodFixups = map[string]string{
	"PUT /labels/{id}": "POST",
}

func main() {
	in := flag.String("in", "", "Swagger 2.0 JSON input")
	out := flag.String("out", "", "OpenAPI 3 JSON output")
	flag.Parse()
	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: convert-spec -in swagger.json -out openapi.json")
		os.Exit(2)
	}
	if err := run(*in, *out); err != nil {
		fmt.Fprintln(os.Stderr, "convert-spec:", err)
		os.Exit(1)
	}
}

func run(in, out string) error {
	raw, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	var doc2 openapi2.T
	if err := json.Unmarshal(raw, &doc2); err != nil {
		return fmt.Errorf("parse %s: %w", in, err)
	}
	doc3, err := openapi2conv.ToV3(&doc2)
	if err != nil {
		return fmt.Errorf("convert: %w", err)
	}

	seen := map[string]bool{}
	for path, item := range doc3.Paths.Map() {
		kept := false
		type move struct {
			from, to string
			op       *openapi3.Operation
		}
		var moves []move
		for method, op := range item.Operations() {
			key := method + " " + path
			id, ok := operations[key]
			if !ok {
				item.SetOperation(method, nil)
				continue
			}
			op.OperationID = id
			seen[key] = true
			kept = true
			if to, ok := methodFixups[key]; ok {
				moves = append(moves, move{method, to, op})
			}
		}
		for _, m := range moves {
			if item.GetOperation(m.to) != nil {
				return fmt.Errorf("cannot move %s %s to %s: the path has one already", m.from, path, m.to)
			}
			item.SetOperation(m.from, nil)
			item.SetOperation(m.to, m.op)
		}
		if !kept {
			doc3.Paths.Delete(path)
		}
	}
	for key := range operations {
		if !seen[key] {
			return fmt.Errorf("operation %q is not in %s", key, in)
		}
	}

	b, err := doc3.MarshalJSON()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, b, "", "  "); err != nil {
		return err
	}
	buf.WriteByte('\n')
	if strings.TrimSpace(buf.String()) == "" {
		return fmt.Errorf("empty output")
	}
	return os.WriteFile(out, buf.Bytes(), 0o644)
}
