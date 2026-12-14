# terraform-provider-vikunja

Terraform provider for [Vikunja](https://vikunja.io), built on
[terraform-plugin-framework](https://github.com/hashicorp/terraform-plugin-framework)
with an [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) client.

Status: scaffold. It has the generated client, provider authentication,
`vikunja_project` (resource and data source), and the board-structure
resources `vikunja_project_view`, `vikunja_kanban_bucket` and `vikunja_label`
(docs in `docs/resources/`, examples in `examples/resources/`). Other
resources come later.
It is not published to a registry.

## Provider

```hcl
provider "vikunja" {
  endpoint = "https://vikunja.example.com" # or VIKUNJA_ENDPOINT
  username = "admin"                       # or VIKUNJA_USERNAME
  password = var.vikunja_password          # or VIKUNJA_PASSWORD (sensitive)
}
```

The provider logs in once with `POST /api/v1/login` (a local Vikunja user) and
sends the returned JWT as `Authorization: Bearer <jwt>`. The token is kept in
memory only: it is never written to state, and the password is a sensitive
attribute. Login errors and API errors are reduced to the HTTP status and the
server's `message`, with the password and anything shaped like a JWT removed.
The token is not renewed; a run that outlives it (Vikunja's default is three
days) fails and needs a rerun. The provider logs in once per Terraform command
(plan, apply, ...), and Vikunja limits logins to 10 per minute per IP by
default (`ratelimit.noauthlimit`); the test container raises that limit.

Prefer the environment variables over a literal `password` in a `.tf` file.

Use an `https://` endpoint for anything but a local test instance: with
`http://` the password and the token cross the network in clear text.

## Resources

`vikunja_project` (resource, import by numeric id) and the data source
`vikunja_project` (by `id` or exact `title`):

```hcl
resource "vikunja_project" "home" {
  title       = "Home lab"
  description = "Everything in the rack"
  identifier  = "LAB"
  hex_color   = "00ff00" # six hex digits, no leading #
}

data "vikunja_project" "inbox" {
  title = "Inbox"
}
```

```sh
terraform import vikunja_project.home 12
```

Destroying a project moves it to Vikunja's trash (Vikunja removes it for good
after 30 days); the provider treats a trashed project as gone.

## Development

Needs Go (the version in `go.mod`), `make`, and for the acceptance tests Docker
and a Terraform CLI.

| Command           | What it does                                                        |
| ----------------- | ------------------------------------------------------------------- |
| `make build`      | `go build ./...`                                                    |
| `make test`       | `go test ./...`: unit tests; acceptance tests skip without `TF_ACC` |
| `make testacc`    | acceptance tests against a throwaway Vikunja container (see below)  |
| `make generate`   | regenerate the client from the committed spec (`go generate ./...`) |
| `make fetch-spec` | refresh `openapi/swagger.json` from the live instance (network)     |

### The API client and the spec

The client in `internal/client/client.gen.go` is generated; do not edit it.

- Spec source: `https://issues.sandford.house/api/v1/docs.json` (Vikunja
  v2.8.0). It is Swagger 2.0, which oapi-codegen cannot read.
- `openapi/swagger.json` is that file as fetched. It is committed so that
  generation is offline and reproducible. `make fetch-spec` refreshes it.
- Conversion: `tools/convert-spec` converts Swagger 2.0 to OpenAPI 3 with
  [kin-openapi](https://github.com/getkin/kin-openapi)'s `openapi2conv`, keeps
  only the operations in its `operations` table (and gives each an
  `operationId`, because Vikunja's spec has none), and writes
  `openapi/openapi.json`. The output is deterministic.
- Generation: `internal/client/generate.go` holds two `go:generate` lines: the
  conversion, then `go tool oapi-codegen` (pinned by the `tool` directive in
  `go.mod`) with `internal/client/cfg.yaml`.

To use another endpoint in a later resource: add it to `operations` in
`tools/convert-spec/main.go`, run `make generate`, commit the changed files.
CI fails if `make generate` leaves a diff.

### Acceptance tests

`make testacc` runs `scripts/testacc.sh`, which:

1. starts `vikunja/vikunja:2.8.0` (override with `VIKUNJA_IMAGE`) with an
   in-memory SQLite database, published on a random port of `127.0.0.1`,
2. registers a user `admin` with a random password through `POST /register`,
3. runs `go test` with `TF_ACC=1` and `VIKUNJA_ENDPOINT`, `VIKUNJA_USERNAME`,
   `VIKUNJA_PASSWORD` pointing at that container,
4. removes the container on exit, also on failure or Ctrl-C.

The tests refuse to run against any host except `localhost`, `127.0.0.1` or
`::1`, and nothing in the repo contacts `issues.sandford.house` except
`make fetch-spec`.

The script stops if there is no `terraform` on `PATH` (and no
`TF_ACC_TERRAFORM_PATH`), because the testing library would otherwise download
one.

## CI

`.github/workflows/test.yml` runs on pull requests and on `main`: build, vet,
gofmt and unit tests; the generate check; and `make testacc`. The build and
generate jobs run on the org's self-hosted runner (`runs-on: self-hosted`).
The acceptance job runs on `ubuntu-latest` because it needs a Docker daemon,
which the self-hosted runners do not have (the Terraform CLI comes from
`setup-terraform`). Move it back to `self-hosted` once a runner has Docker.
The job fails if a `tfvikunja-acc-*` container is left behind.
