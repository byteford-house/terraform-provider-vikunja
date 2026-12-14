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
//  3. writes the result as indented JSON with a trailing newline, so the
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
