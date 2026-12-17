# vikunja_project_team_share (resource)

A project shared with a Vikunja team: every member of the team, also those
added later, sees it with the given permission. The team must already exist
(`vikunja_team`). The provider's user must be an admin of the project.

Not to be confused with `vikunja_project_share`, which is a link share (anyone
with the link, no account).

## Example

```hcl
resource "vikunja_project" "home" {
  title = "Home lab"
}

resource "vikunja_team" "ops" {
  name = "Ops"
}

resource "vikunja_project_team_share" "ops" {
  project_id = vikunja_project.home.id
  team_id    = vikunja_team.ops.id
  permission = 1
}
```

(also in `examples/resources/vikunja_project_team_share/resource.tf`)

## Arguments

- `project_id` (number, required): id of the project. Changing it replaces the
  share.
- `team_id` (number, required): id of the team. Changing it replaces the share.
- `permission` (number, optional): 0 = read only (default), 1 = read and
  write, 2 = admin. Changed in place. Other values are rejected when planning.

## Attributes

- `id` (string): `<project_id>/<team_id>`, the import id.

## Errors

Vikunja's answer is shown, and nothing else of the response:

- A team that already has access: `HTTP 409: This team already has access.`
- A team that does not exist: `HTTP 404`. A project that does not exist: `HTTP 404`.
- Not an admin of the project: `HTTP 403`.

## Import

Import id: `<project_id>/<team_id>`, both numbers.

```sh
terraform import vikunja_project_team_share.ops 12/5
```

Anything else fails with an "Invalid import id" error.

A share that was removed outside Terraform, and a project that was deleted,
disappear from the state on the next refresh. The provider finds the share in
`GET /projects/{id}/teams`.

## API token

The groups `projects_teams` (and `projects_users` for the user share); see
"API token permissions" in the provider documentation.
