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
//  3. applies the fixups below for operations whose Swagger description is
//     wrong (a missing request body, a mistyped path parameter, the wrong
//     HTTP method),
//  4. writes the result as indented JSON with a trailing newline, so the
//     output is byte-for-byte reproducible.
//
// Usage: go run ./tools/convert-spec -in openapi/swagger.json -out openapi/openapi.json
package main

import (
	"bytes"
	"encoding/json"
	"errors"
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
	"PUT /labels/{id}":    "updateLabel", // served as POST, see fixups
	"DELETE /labels/{id}": "deleteLabel",

	"GET /projects/{id}/webhooks":                "listWebhooks",
	"PUT /projects/{id}/webhooks":                "createWebhook",
	"POST /projects/{id}/webhooks/{webhookID}":   "updateWebhook",
	"DELETE /projects/{id}/webhooks/{webhookID}": "deleteWebhook",

	"GET /teams":                              "listTeams",
	"PUT /teams":                              "createTeam",
	"GET /teams/{id}":                         "getTeam",
	"POST /teams/{id}":                        "updateTeam",
	"DELETE /teams/{id}":                      "deleteTeam",
	"PUT /teams/{id}/members":                 "addTeamMember",
	"DELETE /teams/{id}/members/{username}":   "removeTeamMember",
	"POST /teams/{id}/members/{userID}/admin": "toggleTeamMemberAdmin",

	"GET /projects/{project}/shares":            "listLinkShares",
	"PUT /projects/{project}/shares":            "createLinkShare",
	"GET /projects/{project}/shares/{share}":    "getLinkShare",
	"DELETE /projects/{project}/shares/{share}": "deleteLinkShare",

	// Sharing a project with a user (by name) and with a team (by id).
	"GET /projects/{id}/users":                    "listProjectUsers",
	"PUT /projects/{id}/users":                    "createProjectUser",
	"POST /projects/{projectID}/users/{userID}":   "updateProjectUser",
	"DELETE /projects/{projectID}/users/{userID}": "deleteProjectUser",
	"GET /projects/{id}/teams":                    "listProjectTeams",
	"PUT /projects/{id}/teams":                    "createProjectTeam",
	"POST /projects/{projectID}/teams/{teamID}":   "updateProjectTeam",
	"DELETE /projects/{projectID}/teams/{teamID}": "deleteProjectTeam",

	// Users (the admin endpoints need a Vikunja Pro licence) and API tokens.
	"GET /admin/users":               "listAdminUsers",
	"POST /admin/users":              "createAdminUser",
	"DELETE /admin/users/{id}":       "deleteAdminUser",
	"PATCH /admin/users/{id}/admin":  "setAdminUserAdmin",
	"PATCH /admin/users/{id}/status": "setAdminUserStatus",
	"GET /tokens":                    "listAPITokens",
	"PUT /tokens":                    "createAPIToken",
	"DELETE /tokens/{tokenID}":       "deleteAPIToken",
}

// fixups corrects operations whose Swagger description does not match what
// the Vikunja server accepts. Each one is applied after the conversion and
// fails the run when its target is not found, so a fixed upstream spec makes
// the generate step point at the entry to delete. A fixup gets the path item
// and the method the operation is filed under, so it can also move it.
var fixups = map[string]func(item *openapi3.PathItem, method string, op *openapi3.Operation) error{
	// The spec lists no request body for this POST, but the server reads the
	// webhook (events, and it validates target_url) from the body.
	"POST /projects/{id}/webhooks/{webhookID}": func(_ *openapi3.PathItem, _ string, op *openapi3.Operation) error {
		if op.RequestBody != nil {
			return errors.New("already has a request body")
		}
		body := openapi3.NewRequestBody().
			WithRequired(true).
			WithJSONSchemaRef(openapi3.NewSchemaRef("#/components/schemas/models.Webhook", nil))
		op.RequestBody = &openapi3.RequestBodyRef{Value: body}
		return nil
	},
	// The spec types the username path parameter as integer.
	"DELETE /teams/{id}/members/{username}": func(_ *openapi3.PathItem, _ string, op *openapi3.Operation) error {
		return pathParamToString(op, "username")
	},
	// The spec calls the last path parameter userID and types it as integer,
	// but the route binds the user's name (Vikunja's TeamMember.Update looks
	// the user up by username).
	"POST /teams/{id}/members/{userID}/admin": func(_ *openapi3.PathItem, _ string, op *openapi3.Operation) error {
		return pathParamToString(op, "userID")
	},
	// The spec calls the last path parameter userID and types it as integer,
	// but the route is /projects/:project/users/:user and binds the user's
	// name (ProjectUser.Username has `param:"user"`).
	"POST /projects/{projectID}/users/{userID}": func(_ *openapi3.PathItem, _ string, op *openapi3.Operation) error {
		return pathParamToString(op, "userID")
	},
	"DELETE /projects/{projectID}/users/{userID}": func(_ *openapi3.PathItem, _ string, op *openapi3.Operation) error {
		return pathParamToString(op, "userID")
	},
	// Vikunja v2.8.0 documents "Update a label" as PUT /labels/{id}, but its
	// router (pkg/routes/routes.go) only has POST /labels/:label for it; every
	// other update in the API is a POST as well.
	"PUT /labels/{id}": func(item *openapi3.PathItem, method string, op *openapi3.Operation) error {
		return moveOperation(item, method, "POST", op)
	},
}

// moveOperation files op under another HTTP method of the same path.
func moveOperation(item *openapi3.PathItem, from, to string, op *openapi3.Operation) error {
	if item.GetOperation(to) != nil {
		return fmt.Errorf("cannot move %s to %s: the path has one already", from, to)
	}
	item.SetOperation(from, nil)
	item.SetOperation(to, op)
	return nil
}

// pathParamToString changes an integer path parameter to a string.
func pathParamToString(op *openapi3.Operation, name string) error {
	for _, p := range op.Parameters {
		if p.Value != nil && p.Value.In == "path" && p.Value.Name == name {
			if p.Value.Schema == nil || p.Value.Schema.Value == nil || !p.Value.Schema.Value.Type.Is("integer") {
				return fmt.Errorf("path parameter %q is not an integer", name)
			}
			p.Value.Schema = openapi3.NewStringSchema().NewRef()
			return nil
		}
	}
	return fmt.Errorf("no path parameter %q", name)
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
			if fix, ok := fixups[key]; ok {
				if err := fix(item, method, op); err != nil {
					return fmt.Errorf("fixup for %q: %w", key, err)
				}
			}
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
