# terraform-provider-vikunja

Terraform provider for [Vikunja](https://vikunja.io), built on
[terraform-plugin-framework](https://github.com/hashicorp/terraform-plugin-framework)
with an [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) client.

Status: early. It has the generated client, provider authentication,
`vikunja_project` (resource and data source), `vikunja_project_webhook`,
`vikunja_team`, `vikunja_team_member`, `vikunja_project_share` and the
board-structure resources `vikunja_project_view`, `vikunja_kanban_bucket` and
`vikunja_label` (docs in `docs/resources/`, examples in `examples/resources/`).
Other resources come later. It is not published to a registry.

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

| Resource                  | Import id                 | Updated in place                          |
| ------------------------- | ------------------------- | ----------------------------------------- |
| `vikunja_project`         | `<project_id>`            | everything                                |
| `vikunja_project_webhook` | `<project_id>/<webhook_id>` | `events` (the rest replaces the webhook) |
| `vikunja_team`            | `<team_id>`               | everything                                |
| `vikunja_team_member`     | `<team_id>/<username>`    | `admin` (the rest replaces the membership) |
| `vikunja_project_share`   | `<project_id>/<share_id>` | nothing (Vikunja cannot change a link share) |

Every resource has an `id`; for the ones under a project or team it is the
import id above. The numeric ids are also exposed (`webhook_id`, `share_id`,
`user_id`).

### vikunja_project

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

### vikunja_project_webhook

```hcl
resource "vikunja_project_webhook" "notify" {
  project_id = vikunja_project.home.id
  target_url = "https://hooks.example.com/vikunja"
  events     = ["task.created", "task.updated"] # names: GET /api/v1/webhooks/events

  secret              = var.webhook_secret # optional, signs the requests (HMAC)
  basic_auth_user     = "vikunja"          # optional, needs basic_auth_password
  basic_auth_password = var.webhook_password
}
```

```sh
terraform import vikunja_project_webhook.notify 12/3
```

Vikunja can only change the events of a webhook, so changing `target_url`,
`secret` or the Basic Auth values replaces it. Vikunja has no endpoint for a
single webhook; the provider reads it from the project's webhook list.

### vikunja_team and vikunja_team_member

```hcl
resource "vikunja_team" "ops" {
  name        = "Ops"
  description = "People who run the lab"
}

resource "vikunja_team_member" "alice" {
  team_id  = vikunja_team.ops.id
  username = "alice" # the user must already exist
  admin    = true
}

resource "vikunja_team_member" "bob" {
  team_id  = vikunja_team.ops.id
  username = "bob"
}
```

```sh
terraform import vikunja_team.ops 5
terraform import vikunja_team_member.alice 5/alice
```

Members are a separate resource, `vikunja_team_member`, and not an attribute
of `vikunja_team`. Reason: Vikunja adds the user the provider logs in as to
every team it creates, as an admin. A members list on the team would always
disagree with that implicit member, or would make Terraform remove it. With one
resource per member, Terraform manages exactly the members it declares, and the
provider's own user stays where Vikunja put it. Consequences:

- The provider's user cannot be declared as a `vikunja_team_member` (Vikunja
  answers that it is already a member) and its admin flag is not managed.
- The provider's user must be an admin of the team to add and remove members;
  that is the case for teams it created, and `terraform import` of someone
  else's team needs an admin login.
- Users are not created by this provider yet; `username` must name an existing
  user.
- Vikunja only offers a toggle for the admin flag. The provider reads the
  current value and toggles only when it differs, so applies are idempotent.
  The toggle route takes the user *name* although Vikunja's API description
  calls the parameter `userID`; `tools/convert-spec` corrects that.

Vikunja answers `403`, not `404`, when you ask for a team that does not
exist. The provider settles that by looking for the team in the list of the
user's teams, and treats a team that is not listed as gone.

### vikunja_project_share

Link shares only (`/projects/{project}/shares`). Sharing a project with a team
or user is not part of the provider yet.

```hcl
resource "vikunja_project_share" "guests" {
  project_id = vikunja_project.home.id
  name       = "guests"
  permission = 0 # 0 read only (default), 1 read and write, 2 admin
  password   = var.share_password # optional
}

output "share_hash" {
  value     = vikunja_project_share.guests.hash
  sensitive = true
}
```

```sh
terraform import vikunja_project_share.guests 12/4
```

Vikunja cannot change a link share: every argument replaces it, and replacing
it makes a new `hash`, so the old link stops working.

### Values that are hidden from plan output

These attributes are `Sensitive`: Terraform does not print them in plans, and
Vikunja treats most of them as write-only.

| Attribute                                | Resource                  | Why                                                                                   |
| ---------------------------------------- | ------------------------- | ------------------------------------------------------------------------------------- |
| `secret`                                 | `vikunja_project_webhook` | Write-only: the API never returns it.                                                 |
| `basic_auth_user`, `basic_auth_password` | `vikunja_project_webhook` | Write-only: the API never returns them.                                               |
| `password`                               | `vikunja_project_share`   | Write-only: the API never returns it.                                                 |
| `hash`                                   | `vikunja_project_share`   | The secret part of the share link. The API returns it on every read, not only at creation, but anyone who has it can open the project. |

Consequences of "write-only":

- The values are kept in the Terraform state exactly as configured (state is
  not encrypted: protect it). Drift in them is not detected.
- `terraform import` cannot recover them. After importing a webhook or share
  whose configuration sets one of them, the next plan wants to replace the
  resource, because the state has no value to compare. Leave the value out of
  the configuration for an imported resource that you do not want to replace.
- Changing one of them replaces the resource (the API cannot change it).

Keep the values in variables or environment variables, not in `.tf` files.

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

Vikunja's Swagger has a few mistakes that would make the generated client
wrong. `tools/convert-spec` corrects them in its `fixups` table, not in the
committed `swagger.json` and not in the generated client: the webhook update
(`POST /projects/{id}/webhooks/{webhookID}`) has no request body in the spec,
and the member routes (`DELETE .../members/{username}`, `POST
.../members/{userID}/admin`) type a user *name* as an integer. A fixup fails
the conversion when its target no longer looks like that, so a corrected
upstream spec shows up as a failing `make generate` that points at the entry to
delete.

### Acceptance tests

`make testacc` runs `scripts/testacc.sh`, which:

1. starts `vikunja/vikunja:2.8.0` (override with `VIKUNJA_IMAGE`) with an
   in-memory SQLite database, published on a random port of `127.0.0.1`,
2. registers a user `admin` with a random password through `POST /register`,
3. runs `go test` with `TF_ACC=1` and `VIKUNJA_ENDPOINT`, `VIKUNJA_USERNAME`,
   `VIKUNJA_PASSWORD` pointing at that container,
4. removes the container on exit, also on failure or Ctrl-C.

Tests that need users (team members) register them through the same
`POST /register` with random names; the containers are thrown away.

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
