// Package client is a Vikunja API client generated from the Vikunja OpenAPI
// description. Do not edit client.gen.go; run `make generate`.
package client

// Step 1: Swagger 2.0 (openapi/swagger.json, as served by Vikunja at
// /api/v1/docs.json) -> OpenAPI 3 (openapi/openapi.json), restricted to the
// operations the provider uses.
//go:generate go run ../../tools/convert-spec -in ../../openapi/swagger.json -out ../../openapi/openapi.json

// Step 2: OpenAPI 3 -> Go client, with oapi-codegen pinned by the `tool`
// directive in go.mod.
//go:generate go tool oapi-codegen -config cfg.yaml ../../openapi/openapi.json
