# vikunja_project_user_share (resource)

A project shared with one Vikunja user, who then sees it with the given
permission. The user must already exist. The provider's user must be an admin
of the project.

Not to be confused with `vikunja_project_share`, which is a link share (anyone
with the link, no account).

## Example

```hcl
resource "vikunja_project" "home" {
  title = "Home lab"
}

resource "vikunja_project_user_share" "bot" {
  project_id = vikunja_project.home.id
  username   = "bot-dev"
  permission = 1
}
```

(also in `examples/resources/vikunja_project_user_share/resource.tf`)

## Arguments

- `project_id` (number, required): id of the project. Changing it replaces the
  share.
- `username` (string, required): user name of the user to share with. Changing
  it replaces the share.
- `permission` (number, optional): 0 = read only (default), 1 = read and
  write, 2 = admin. Changed in place. Other values are rejected when planning.

## Attributes

- `id` (string): `<project_id>/<username>`, the import id.

## Errors

Vikunja's answer is shown, and nothing else of the response:

- Sharing with the project's owner: `HTTP 409: This user already has access to
  this project.`
- Sharing with a user that already has access: the same 409.
- A user that does not exist: `HTTP 404`. A project that does not exist: `HTTP 404`.
- Not an admin of the project: `HTTP 403`.

## Import

Import id: `<project_id>/<username>`.

```sh
terraform import vikunja_project_user_share.bot 12/bot-dev
```

Anything else fails with an "Invalid import id" error.

A share that was removed outside Terraform, and a project that was deleted,
disappear from the state on the next refresh. The provider finds the share in
`GET /projects/{id}/users`; the user name is compared without regard to case and
stays as written in the configuration.

## API token

The groups `projects_users` (and `projects_teams` for the team share); see
"API token permissions" in the provider documentation.
