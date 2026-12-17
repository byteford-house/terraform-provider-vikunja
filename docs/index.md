# Vikunja provider

Manage a [Vikunja](https://vikunja.io) instance. The provider authenticates with
an API token, or logs in with a local user. Set one of the two, never both.

## Example

With an API token (works for an instance that has no local users, such as an
OIDC-only one):

```hcl
provider "vikunja" {
  endpoint  = "https://vikunja.example.com"
  api_token = var.vikunja_api_token # or VIKUNJA_API_TOKEN
}
```

With a local user:

```hcl
provider "vikunja" {
  endpoint = "https://vikunja.example.com"
  username = "admin"
  password = var.vikunja_password # or VIKUNJA_PASSWORD
}
```

## Arguments

| Argument    | Environment variable | Sensitive | What                                                            |
| ----------- | -------------------- | --------- | --------------------------------------------------------------- |
| `endpoint`  | `VIKUNJA_ENDPOINT`   | no        | Base URL of the instance (`/api/v1` is added). Required.        |
| `api_token` | `VIKUNJA_API_TOKEN`  | yes       | A Vikunja API token (`tk_...`), sent as the Bearer token.       |
| `username`  | `VIKUNJA_USERNAME`   | no        | A local user to log in as. Needs `password`.                    |
| `password`  | `VIKUNJA_PASSWORD`   | yes       | The password of that user. Needs `username`.                    |

All four are optional in the schema; the provider checks them when it is
configured (the attribute wins over the environment variable):

- `api_token` together with `username` or `password` is an error ("Conflicting
  Vikunja credentials"). Attributes and environment variables count alike.
- None of `api_token`, `username` and `password` is an error ("Missing Vikunja
  credentials"); only one of `username` and `password` is an error too.
- With `api_token` the provider makes no login request (`POST /api/v1/login` is
  not called) and does not contact the server until the first resource does.
  Whitespace around the token is ignored.
- With `username` and `password` the provider logs in once per Terraform command
  and sends the JWT it gets.

Neither a JWT nor an API token is renewed; after either expires every request
fails with HTTP 401. The token, the password and anything shaped like a JWT or an
API token are removed from error messages.

## API token permissions

An API token is limited to the route groups chosen when it was created, and acts
as its owner. The keys are those of `GET /api/v1/routes` (Vikunja v2.8.0). For
`vikunja_project`, `vikunja_project_view`, `vikunja_kanban_bucket` and
`vikunja_label`:

Read-only (`terraform plan`, `terraform refresh`):

```hcl
permissions = {
  labels         = ["read_all", "read_one"]
  projects       = ["read_one", "views_buckets"]
  projects_views = ["read_one"]
}
```

Read and write (`terraform apply`):

```hcl
permissions = {
  labels         = ["create", "delete", "read_all", "read_one", "update"]
  projects       = ["create", "delete", "read_one", "update", "views_buckets", "views_buckets_create", "views_buckets_delete", "views_buckets_update"]
  projects_views = ["create", "delete", "read_one", "update"]
}
```

`views_buckets*` are the kanban bucket routes, which Vikunja files under
`projects`. `labels.read_all` is needed even for a refresh: Vikunja answers 403
for a label that no longer exists, and the provider looks it up in the list of
labels. The data source `vikunja_project` needs `projects.read_all` to find a
project by `title`. A token without a permission gets HTTP 401.

The README has the same sets and says which resources are not covered by them;
a unit test fails when the two documents differ from the sets the tests use.

`vikunja_project_user_share` and `vikunja_project_team_share` call only the
routes of the groups `projects_users` and `projects_teams`. Read-only:

```hcl
permissions = {
  projects_teams = ["read_all"]
  projects_users = ["read_all"]
}
```

Read and write:

```hcl
permissions = {
  projects_teams = ["create", "delete", "read_all", "update"]
  projects_users = ["create", "delete", "read_all", "update"]
}
```

The user that owns the token must be an admin of the shared project.

## Resources that log in themselves

- `vikunja_api_token` in login mode takes its own `username` and `password` and
  logs in as that user, whatever the provider uses. Vikunja never lets an API
  token call `/tokens`, so on an instance without local users make the token in
  the UI (Settings > API Tokens) and pass it as `api_token`.
- `vikunja_bot_user` and `vikunja_api_token` in bot mode (`bot_id`) need the
  provider itself to be logged in (`username` and `password`): Vikunja answers
  HTTP 401 on `/api/v2/user/bots` and `/api/v2/tokens` to an API token, even one
  with every route-group permission (run against the acceptance container).
  No Vikunja Pro licence is needed.
- `vikunja_user` uses `/admin/users` (Vikunja Pro licence, instance admin). With
  an API token it should work for an admin's token that holds the `admin` route
  group permissions. This is inferred from the Vikunja source and **not tested**:
  the acceptance container has no licence.
