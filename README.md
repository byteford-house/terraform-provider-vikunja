# terraform-provider-vikunja

Terraform provider for [Vikunja](https://vikunja.io), built on
[terraform-plugin-framework](https://github.com/hashicorp/terraform-plugin-framework)
with an [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) client.

Status: early. It has the generated client, provider authentication,
`vikunja_project` (resource and data source), `vikunja_project_webhook`,
`vikunja_team`, `vikunja_team_member`, `vikunja_project_share`, `vikunja_user`,
`vikunja_bot_user`, `vikunja_api_token` and the board-structure resources
`vikunja_project_view`,
`vikunja_kanban_bucket` and `vikunja_label` (docs in `docs/resources/`,
examples in `examples/resources/`). Other resources come later. It has a
release pipeline (see [Releases](#releases)) but no release yet, and it is not
yet published to the Terraform Registry: that needs the manual steps listed
under Releases.

## Provider

The provider authenticates in one of two ways. Set one of them, never both.

An API token (no local user and no password needed, so it works for an
OIDC-only instance):

```hcl
provider "vikunja" {
  endpoint  = "https://vikunja.example.com" # or VIKUNJA_ENDPOINT
  api_token = var.vikunja_api_token         # or VIKUNJA_API_TOKEN (sensitive)
}
```

Or a local Vikunja user:

```hcl
provider "vikunja" {
  endpoint = "https://vikunja.example.com" # or VIKUNJA_ENDPOINT
  username = "admin"                       # or VIKUNJA_USERNAME
  password = var.vikunja_password          # or VIKUNJA_PASSWORD (sensitive)
}
```

- `api_token` (or `VIKUNJA_API_TOKEN`) is a Vikunja API token (`tk_...`, made in
  the UI under Settings > API Tokens or with `PUT /api/v1/tokens`). The provider
  sends it as `Authorization: Bearer tk_...` and makes **no** login request.
  It is a sensitive attribute and is never written to state or logs; it is
  removed from error messages, together with anything else shaped like an API
  token. Whitespace around it (a trailing newline from a file) is ignored.
- `username` and `password` (or `VIKUNJA_USERNAME` and `VIKUNJA_PASSWORD`) must
  both be set when `api_token` is not. The provider then logs in once with
  `POST /api/v1/login` (a local Vikunja user) and sends the returned JWT as the
  Bearer token. The JWT is kept in memory only. The login is repeated for every
  Terraform command (plan, apply, ...), and Vikunja limits logins to 10 per
  minute per IP by default (`ratelimit.noauthlimit`); the test container raises
  that limit.
- `api_token` together with `username` or `password` is an error ("Conflicting
  Vikunja credentials"), and so is none of them ("Missing Vikunja credentials").
  Attributes and environment variables count alike: `api_token` in the provider
  block and `VIKUNJA_PASSWORD` in the environment conflict too. Unset the
  variables you do not use.
- Login errors and API errors are reduced to the HTTP status and the server's
  `message`, with the password, the token and anything shaped like a JWT or an
  API token removed.
- Neither the JWT nor an API token is renewed. A JWT expires after Vikunja's
  default of three days; an API token expires at the `expires_at` it was created
  with. After that every request fails with HTTP 401 and the run needs a new
  token. The provider does not call the server while it is configured, so a bad
  or expired token shows up on the first resource, not before.

Prefer the environment variables over a literal `password` or `api_token` in a
`.tf` file.

Use an `https://` endpoint for anything but a local test instance: with
`http://` the password, the token and the JWT cross the network in clear text.

### API token permissions

An API token is limited to the route groups chosen when it was created, and acts
as the user that owns it: it sees only that user's projects and labels. The keys
are those of `GET /api/v1/routes` (Vikunja v2.8.0). The sets below are for the
resources `vikunja_project`, `vikunja_project_view`, `vikunja_kanban_bucket` and
`vikunja_label`; the acceptance test creates its tokens from them and checks each
key against `GET /routes` of a real Vikunja, and a unit test runs the four
resources against a server that refuses every route the set does not cover.

Read-only: enough for `terraform plan` and `terraform refresh`.
`labels.read_all` is in it because Vikunja answers 403 for a label that no
longer exists, and the provider settles that by listing the labels.

```hcl
permissions = {
  labels         = ["read_all", "read_one"]
  projects       = ["read_one", "views_buckets"]
  projects_views = ["read_one"]
}
```

Read and write: what `terraform apply` needs (create, update and delete as
well). The acceptance test uses exactly this set.

```hcl
permissions = {
  labels         = ["create", "delete", "read_all", "read_one", "update"]
  projects       = ["create", "delete", "read_one", "update", "views_buckets", "views_buckets_create", "views_buckets_delete", "views_buckets_update"]
  projects_views = ["create", "delete", "read_one", "update"]
}
```

(`views_buckets*` are the kanban bucket routes, which Vikunja files under
`projects`.) The data source `vikunja_project` also needs `projects.read_all` to
find a project by `title`; by `id` it needs only `projects.read_one`. A token
without a permission is answered with HTTP 401.

The share resources `vikunja_project_user_share` and `vikunja_project_team_share`
need their own groups, `projects_users` and `projects_teams`. They call only the
routes below, so the sets are the whole permission list for a token that only
manages shares (projects and teams made some other way); add them to the sets
above for a token that also makes the project. The user the token belongs to
must be an admin of the project, as for any share. The acceptance test makes a
token from exactly these sets, checks each key against `GET /routes` of a real
Vikunja, and runs both resources with it.

Read-only (`terraform plan`, `terraform refresh`):

```hcl
permissions = {
  projects_teams = ["read_all"]
  projects_users = ["read_all"]
}
```

Read and write (`terraform apply`):

```hcl
permissions = {
  projects_teams = ["create", "delete", "read_all", "update"]
  projects_users = ["create", "delete", "read_all", "update"]
}
```

Other resources need other groups; list the keys with `GET /api/v1/routes` (as a
logged-in user) or in the token form of the UI.

### Which resources need more than the provider's token

- `vikunja_api_token` in login mode (`username` and `password`) logs in itself: it
  takes the `username` and `password` of
  the user the token is for (in its own arguments) and calls `POST /login` and
  `PUT /tokens` as that user, whatever the provider is authenticated with.
  Vikunja has no token route that an API token may use (`/tokens` is never
  available to tokens), so this cannot work without a password. On an
  OIDC-only instance make the token in the UI and pass it as `api_token`.
- `vikunja_bot_user` and `vikunja_api_token` in bot mode (`bot_id`) use the
  provider's **own credential**, which must be a **login** (`username` and
  `password` in the provider block): Vikunja answers HTTP 401 to an API token
  on `/api/v2/user/bots` and `/api/v2/tokens`, whatever route-group permissions
  it has. See [vikunja_bot_user](#vikunja_bot_user). The user is the bots' owner,
  so the provider needs the login of a user that is meant to own the bots.
- `vikunja_user` uses the admin API (`/admin/users`), which needs a Vikunja Pro
  licence with the `admin_panel` feature and an instance admin. From the source
  of Vikunja v2.8.0 (INFERRED, **not tested**: the test container has no
  licence) it should work with an API token of an instance admin that holds the
  `admin` route group permissions; Vikunja answers 404, as for any hidden route,
  when the licence, the admin flag or a permission is missing.
- The other resources (`vikunja_project_webhook`, `vikunja_team`,
  `vikunja_team_member`, `vikunja_project_share`) have not been run with a token.
  They call ordinary routes that tokens can be given, so they should work with
  the right permissions; the sets above do not cover them.

## Resources

| Resource                     | Import id                   | Updated in place                                    |
| ---------------------------- | --------------------------- | --------------------------------------------------- |
| `vikunja_project`            | `<project_id>`              | everything                                          |
| `vikunja_project_webhook`    | `<project_id>/<webhook_id>` | `events` (the rest replaces the webhook)            |
| `vikunja_team`               | `<team_id>`                 | everything                                          |
| `vikunja_team_member`        | `<team_id>/<username>`      | `admin` (the rest replaces the membership)          |
| `vikunja_project_share`      | `<project_id>/<share_id>`   | nothing (Vikunja cannot change a link share)        |
| `vikunja_project_user_share` | `<project_id>/<username>`   | `permission` (the rest replaces the share)          |
| `vikunja_project_team_share` | `<project_id>/<team_id>`    | `permission` (the rest replaces the share)          |
| `vikunja_user`               | `<user_id>`                 | `is_admin`, `disabled` (the rest replaces the user) |
| `vikunja_bot_user`           | `<bot_user_id>`             | everything                                          |
| `vikunja_api_token`          | none (see below)            | nothing (Vikunja cannot change a token)             |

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

Vikunja creates four views (List, Gantt, Table, Kanban) with every new project.
They are kept by default, so a project with one `vikunja_project_view` has five
views. To get only the views Terraform declares, set `delete_default_views`
(optional bool, default `false`):

```hcl
resource "vikunja_project" "home" {
  title                = "Home lab"
  delete_default_views = true # delete Vikunja's four views when the project is created
}
```

It acts **only when the project is created**: right after creating the project
the provider deletes the views it has at that moment, which are Vikunja's four.
Views declared as `vikunja_project_view` are created after the project and are
not touched. Setting the option on an existing or imported project deletes
nothing, and `Read` and `Update` never delete a view. It does not force a
replacement, and a configuration that does not set it plans no change. The
equivalent option for the buckets of a kanban view is `delete_default_buckets`
on `vikunja_project_view` (see `docs/resources/project_view.md`).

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
- `username` must name an existing user: create it with `vikunja_user` (needs
  Vikunja Pro, see below) or let it register itself.
- Vikunja only offers a toggle for the admin flag. The provider reads the
  current value and toggles only when it differs, so applies are idempotent.
  The toggle route takes the user *name* although Vikunja's API description
  calls the parameter `userID`; `tools/convert-spec` corrects that.

Vikunja answers `403`, not `404`, when you ask for a team that does not
exist. The provider settles that by looking for the team in the list of the
user's teams, and treats a team that is not listed as gone.

### vikunja_project_share

Link shares only (`/projects/{project}/shares`). To share a project with a user
or a team see `vikunja_project_user_share` and `vikunja_project_team_share`
below.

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

### vikunja_project_user_share and vikunja_project_team_share

Share a project with one user (by user name) or with a team (by id), so that
they see it in their own Vikunja. This is what lets a bot or a team member see
a project that somebody else owns.

```hcl
resource "vikunja_project_user_share" "bot" {
  project_id = vikunja_project.home.id
  username   = "bot-dev" # the user must already exist
  permission = 1         # 0 read only (default), 1 read and write, 2 admin
}

resource "vikunja_project_team_share" "ops" {
  project_id = vikunja_project.home.id
  team_id    = vikunja_team.ops.id
  # permission defaults to 0, read only
}
```

```sh
terraform import vikunja_project_user_share.bot 12/bot-dev
terraform import vikunja_project_team_share.ops 12/5
```

- `permission` is changed in place; `project_id` and `username` / `team_id`
  replace the share.
- The provider's user must be an admin of the project (the owner is).
- The names are not `vikunja_project_share`, which is the link share. A link
  share is not a user: it has a `hash` and no account.
- Sharing with the project's owner fails with what Vikunja answers (`HTTP 409:
  This user already has access to this project.`), as does a user or team that
  does not exist (`HTTP 404`) or one that already has access (`HTTP 409`). The
  error shows Vikunja's `message` and nothing else.
- A team share covers every member of the team, also those added later.
- Vikunja lists the users and teams a project is shared with, 50 per page; a
  refresh looks the share up there. A share that is no longer in the list, or a
  project that no longer exists, is removed from the state.
- The provider compares user names without regard to case when it looks a share
  up in the list; the name stays as you wrote it in the configuration.
- The routes take the user *name* in the last path segment although Vikunja's
  API description calls it `userID`; `tools/convert-spec` corrects that.
- The token permissions for both are in "API token permissions" above.

### vikunja_user

Needs a **Vikunja Pro licence**. The resource uses Vikunja's admin API
(`/api/v1/admin/users`), which Vikunja only serves when the instance has a Pro
licence with the `admin_panel` feature and the provider logs in as an instance
admin; otherwise every call answers `404`. The provider reports that as an
error that names the licence on create, read and update (a read never takes it
for "the user is gone"); on delete a `404` counts as an already deleted user.
See
<https://vikunja.io/docs/pro>. The instance at `issues.sandford.house` has no
licence yet, and the acceptance container has none, so this resource is tested
against a fake of the admin API only: it has not been run against a real
Vikunja.

```hcl
resource "vikunja_user" "bot" {
  username = "ci-bot"
  email    = "ci-bot@example.com"
  password = var.bot_password # sensitive, at most 72 bytes
  name     = "CI bot"         # optional

  is_admin = false # optional, updated in place
  disabled = false # optional, updated in place
}
```

```sh
terraform import vikunja_user.bot 7
```

The user is created active (no email confirmation) and can log in with the
password. Vikunja has no endpoint for a single user and none to edit one, so the
provider finds the user in `GET /admin/users` (all pages) and changes only
`is_admin` (`PATCH /admin/users/{id}/admin`) and `disabled`
(`PATCH /admin/users/{id}/status`); changing `username`, `email`, `name` or
`password` replaces the user. Destroying deletes the user at once
(`mode=now`). Vikunja refuses to demote the last admin.

Import needs the numeric id. The password is not returned, so it is empty in the
state after an import; the next apply stores the configured one without
replacing the user.

### vikunja_bot_user

Vikunja's native bot users (`/api/v2/user/bots`): accounts for automation that
have no email and no password and cannot log in. The user name must start with
`bot-`; a configuration with any other prefix fails at plan time ("Invalid bot
user name"). The bot is owned by the user the provider is logged in as, and only
that user can read, change or delete it and make API tokens for it. Deleting a bot
deletes its tokens (and everything else that belongs to it).

```hcl
resource "vikunja_bot_user" "hermes" {
  username = "bot-hermes" # must start with "bot-"
  name     = "Hermes"     # optional; Vikunja's default (the user name) if unset
  disabled = false        # optional, status 2 when true
}
```

```sh
terraform import vikunja_bot_user.hermes 7
```

(also in `examples/resources/vikunja_bot_user/`, and `docs/resources/bot_user.md`)

- **Everything is updated in place** (`PUT /api/v2/user/bots/{bot}` with user
  name, name and status), including the user name: the id stays. A bot cannot be
  created disabled, so `disabled = true` creates it and then disables it.
- Import by the numeric id, for a bot the provider's user owns. A bot that
  was deleted outside Terraform leaves the state on the next refresh. Vikunja
  does not say what it answers for a bot that does not exist (403 is documented
  for one you may not read), so on a 404 or 403 the provider looks for the id in
  `GET /api/v2/user/bots`, the bots you own: not listed is gone, listed is
  answered from the list.
- The v2 routes are called by a small hand-written client
  (`internal/provider/botapi.go`) that reuses the provider's connection and
  credential. The generated client comes from the v1 Swagger document, which has
  neither `/user/bots` nor `owner_id` on the token list, and the v2 document is
  OpenAPI 3.1, which `tools/convert-spec` does not read; seven small calls did not
  justify a second generated client.

**What the provider's own credential needs** (run against the acceptance
container, Vikunja 2.8.0, by `TestAccBotRoutesNeedALogin`; not taken from the
spec): the calls `GET` and `POST /api/v2/user/bots`, `GET /api/v2/user/bots/{bot}`,
`GET /api/v2/tokens?owner_id=` and `POST /api/v2/tokens` with `owner_id` all
answer **HTTP 200/201 to a login** (`username` and `password` of the owner in
the provider block, the JWT of `POST /login`) and **HTTP 401 to an API token
that has every permission of `GET /api/v1/routes`** (25 route groups in that
container). So no choice of route-group permissions makes an API token work:
the provider for these two resources must use `username` and `password`, not
`api_token`. This is consistent with Vikunja's source (INFERRED, v2.8.0
`pkg/models/api_routes.go`): the route groups `tokens` and `user_*` are left out
of the permissions an API token can be given. A provider configured with an
`api_token` fails on create with the HTTP 401 and a hint that names this. If the
provider's user is an OIDC user without a password, it cannot create bots with
this provider.

**No Vikunja Pro licence is needed:** the acceptance container has none, and
bots, their tokens, the update and the delete all work there
(`TestAccBotUserResource`, `TestAccAPITokenForBot`). `vikunja_user` still needs
Pro.

### vikunja_api_token

An API token for a user, for software that talks to Vikunja without a password.
It has two modes; **exactly one must be set** (both, or neither, fails at plan
time):

- **Login mode** (`username` and `password`): the token of that user. This is the
  mode of v0.2.0 and it is unchanged. Vikunja creates a token for the user that is
  logged in, so the resource logs in as that user with `username` and `password`
  and calls `PUT /tokens`; reading and deleting log in the same way. That is one
  login per token and per refresh, against Vikunja's limit of 10 logins per
  minute and IP by default (`ratelimit.noauthlimit`); the test container raises
  it.
- **Bot mode** (`bot_id`): the token of a bot user (`vikunja_bot_user`) that the
  provider's user owns. The provider makes it with **its own credential**:
  `POST /api/v2/tokens` with `owner_id` set to the bot. There is no login as the
  bot (it has no password) and no `username`/`password` in the resource. The
  provider's credential must be a login, see [vikunja_bot_user](#vikunja_bot_user).
  The token is read with `GET /api/v2/tokens?owner_id=<bot>` and deleted with
  `DELETE /api/v2/tokens/{id}`.

```hcl
# Bot mode: the name of the attribute is bot_id.
resource "vikunja_api_token" "hermes" {
  bot_id = vikunja_bot_user.hermes.id
  title  = "hermes"

  # Route group => permissions; the keys are those of GET /api/v1/routes.
  permissions = {
    tasks    = ["read_all", "update"]
    projects = ["read_all"]
  }

  expires_at = "2027-12-31T23:59:59Z" # RFC 3339, required by Vikunja
}

# Login mode.
resource "vikunja_api_token" "ci" {
  username = vikunja_user.bot.username
  password = vikunja_user.bot.password
  title    = "ci"

  permissions = {
    tasks    = ["read_all", "update"]
    projects = ["read_all"]
  }

  expires_at = "2027-12-31T23:59:59Z"
}

output "hermes_token" {
  value     = vikunja_api_token.hermes.token
  sensitive = true
}
```

- `expires_at` and `permissions` are required in both modes. `token` is sensitive
  and lives in the Terraform state only.
- In login mode the user must be able to log in with a password: users made with
  `vikunja_user` or by registration can. Vikunja's built-in bot users cannot
  (they have an owner and no password): use bot mode for them.
- Vikunja requires an expiry (`expires_at`) and rejects a token without one; the
  token stops working at that time. Replacing an expired token is a change of
  `expires_at` in the configuration.
- Vikunja cannot change a token, so every change (`bot_id` included) replaces it:
  a new token value, and the old token answers HTTP 401 from then on.
- Vikunja shows the token value only in the answer that creates the token. That
  is why there is **no import**: a token that Terraform did not create cannot be
  brought into the state with its value. Read only checks that the token is
  still listed (in the user's `GET /tokens`, or in the bot's); if it is gone
  (revoked by hand, or the bot was deleted), the next plan creates a new one. In
  bot mode a refused list (HTTP 403) is settled by the list of your own bots: a
  bot that is not yours any more counts as gone, but a bot that is still yours
  makes it an error, so a wrong credential never drops a token from the state.
- If the user was deleted before the token (login mode), Delete cannot log in and
  fails; remove the token from the state with `terraform state rm`. In bot mode
  deleting the bot deletes its tokens, and Delete of a token whose bot is gone
  succeeds.

**What the bot-mode acceptance test shows** (`TestAccAPITokenForBot`, Vikunja
2.8.0): the token of a bot made with the provider's own login answers HTTP 200 to
`GET /api/v1/projects` (in its permission set) and to `GET /api/v1/user` with the
bot's user name, not the owner's; `GET /api/v1/labels`, outside the set, answers
HTTP 401, so the permission set limits it. The token is listed by
`GET /api/v2/tokens?owner_id=<bot>` and not by the owner's own `GET /api/v1/tokens`
or `GET /api/v2/tokens`. When the token is replaced, the old value answers HTTP
401 and is no longer listed. The test library has no `-replace` flag, so the test
changes `title` (and `expires_at`), which also destroys and creates the token
(`plancheck` asserts the action is a replace); after destroy the last token
answers 401 too.

### Passwords and token values are in the state

`vikunja_user.password`, `vikunja_api_token.password` and
`vikunja_api_token.token` are marked sensitive, so Terraform does not print them
in plans or `terraform show`, but they are **stored in the Terraform state** in
clear text: Vikunja never returns them, so the provider has to keep what was
configured or created. Protect the state like a credential (encrypted remote
backend, restricted access), keep the password in a variable or the environment
and not in a `.tf` file, and treat an output that exposes the token as secret.
The provider scrubs the passwords, tokens and anything shaped like a JWT or an
API token from its error messages and logs.

### Values that are hidden from plan output

These attributes are `Sensitive`: Terraform does not print them in plans, and
Vikunja treats most of them as write-only.

| Attribute                                | Resource                  | Why                                                                                   |
| ---------------------------------------- | ------------------------- | ------------------------------------------------------------------------------------- |
| `secret`                                 | `vikunja_project_webhook` | Write-only: the API never returns it.                                                 |
| `basic_auth_user`, `basic_auth_password` | `vikunja_project_webhook` | Write-only: the API never returns them.                                               |
| `password`                               | `vikunja_project_share`   | Write-only: the API never returns it.                                                 |
| `hash`                                   | `vikunja_project_share`   | The secret part of the share link. The API returns it on every read, not only at creation, but anyone who has it can open the project. |
| `password`                               | `vikunja_user`            | Write-only: the API never returns it. Stored in the state as configured.              |
| `password`                               | `vikunja_api_token`       | The password the provider logs in with as the token's user. Stored in the state as configured. |
| `token`                                  | `vikunja_api_token`       | The token value. Vikunja shows it only when it creates the token.                     |

Consequences of "write-only":

- The values are kept in the Terraform state exactly as configured (state is
  not encrypted: protect it). Drift in them is not detected.
- `terraform import` cannot recover them. After importing a webhook or share
  whose configuration sets one of them, the next plan wants to replace the
  resource, because the state has no value to compare. Leave the value out of
  the configuration for an imported resource that you do not want to replace.
- Changing one of them replaces the resource (the API cannot change it).

Keep the values in variables or environment variables, not in `.tf` files.

## Releases

The provider's address is `registry.terraform.io/byteford-house/vikunja` (set
in `main.go`).

### Cutting a release

Push a semver tag on the commit to release (CI should be green on it):

```sh
git tag v0.1.0
git push origin v0.1.0
```

`.github/workflows/release.yml` runs only for tags matching `v*` (not for pull
requests or pushes to `main`) and runs [GoReleaser](https://goreleaser.com)
(v2, version pinned in the workflow) with `.goreleaser.yml`. It creates a
GitHub release with these assets, named as the Terraform Registry expects:

- `terraform-provider-vikunja_<version>_<os>_<arch>.zip`: one per target,
  holding the binary `terraform-provider-vikunja_v<version>`. Targets: linux
  (amd64, 386, arm, arm64), freebsd (same), windows (amd64, 386), darwin
  (amd64, arm64). `<version>` is the tag without the `v`.
- `terraform-provider-vikunja_<version>_SHA256SUMS` and its detached GPG
  signature `terraform-provider-vikunja_<version>_SHA256SUMS.sig`.
- `terraform-provider-vikunja_<version>_manifest.json`: a copy of
  `terraform-registry-manifest.json` (protocol 6.0, which is what
  terraform-plugin-framework speaks).

The version is built into the binary (`-X main.version=<version>`). Without the
secret `GPG_PRIVATE_KEY` the workflow still builds the release but skips signing
(no `.sig`); the Terraform Registry rejects an unsigned release.

Every pull request runs a dry run (`release-dry-run` in `test.yml`):
`goreleaser check`, then `goreleaser release --snapshot --clean --skip=sign`,
and the job lists `dist/` and checks that all 12 zips exist and that `SHA256SUMS`
lists the manifest (GoReleaser uploads the manifest to the release but does not
copy it into `dist/`). Locally, with GoReleaser v2 installed, run the same command and
look in `dist/` (git ignores it).

### Using a release in a stack

Once the provider is on the registry, a stack pins a version:

```hcl
terraform {
  required_providers {
    vikunja = {
      source  = "byteford-house/vikunja"
      version = "0.1.0"
    }
  }
}
```

Until then, no stack can install it from the registry. A release can still be
used by hand (a `provider_installation` filesystem or network mirror, or a
`dev_overrides` entry in `~/.terraformrc`) by unzipping the matching archive
from the GitHub release and checking it against `SHA256SUMS`.

### Manual steps that stay with Byteford

Nothing below is done by the pipeline or by a bot:

1. Make the repository public (the registry only accepts public repositories),
   or choose another way to distribute the provider (a mirror).
2. Create a GPG key and add the repository secrets `GPG_PRIVATE_KEY` (armored
   private key, `gpg --export-secret-keys --armor <id>`) and `PASSPHRASE`.
3. On registry.terraform.io, sign in with GitHub, add the public half of the
   key (Settings, Signing Keys) and publish the provider (Publish, Provider)
   from this repository under the `byteford-house` namespace.
4. Push the first tag (`v0.1.0`), then check the release has the zips,
   `SHA256SUMS`, `SHA256SUMS.sig` and `manifest.json`, and that the registry
   page shows the version.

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

1. starts `ghcr.io/go-vikunja/vikunja:2.8.0` (the image of `vikunja/vikunja` on
   Docker Hub; override with `VIKUNJA_IMAGE`) with an
   in-memory SQLite database, published on a random port of `127.0.0.1`,
2. registers a user `admin` with a random password through `POST /register`,
3. runs `go test` with `TF_ACC=1` and `VIKUNJA_ENDPOINT`, `VIKUNJA_USERNAME`,
   `VIKUNJA_PASSWORD` pointing at that container (the tests that exercise
   `api_token` clear the two login variables first, because the provider
   refuses both),
4. removes the container on exit, also on failure or Ctrl-C.

Tests that need users (team members, the API token) register them through the
same `POST /register` with random names (and, for the token, a random
password); the containers are thrown away. `TestAccProviderAPIToken` registers a
user, makes two API tokens for it with `PUT /tokens` (the read-only and the
read and write set above), configures the provider with only `api_token`, and
runs a project, a project view, a kanban bucket and a label through create,
read, update, import and destroy with the write token and a plan with the
read-only one. `TestAccBotUserResource` runs `vikunja_bot_user` through plan-time
validation (a user name without `bot-`), create, import, in-place update of user
name, name and status, and destroy. `TestAccAPITokenForBot` makes a bot and a
token for it with the provider's own login, and checks the token against the
container (see `vikunja_bot_user`); `TestAccBotRoutesNeedALogin` calls the bot
routes with a login and with an API token that has every permission, and
`TestAccAPITokenModesAreExclusive` checks the plan-time validation of the two
modes. `vikunja_user` is not covered by the
acceptance tests: Vikunja's `/admin/users` routes need a Pro licence, which the
container does not have. Its unit tests run against a fake of those routes
(`newFakeAPI` in `internal/provider/resources_test.go`).

The share tests (`project_access_acc_test.go`) register a second user and look
at the shared project with that user's own login: `GET /api/v1/projects/<id>`
(the status code only) answers 403 or 404 before the share, 200 while it exists
and 403 or 404 again after it is removed. `TestAccProjectShareAPIToken` makes an
API token from the share sets under "API token permissions", checks their keys
against `GET /routes`, and runs both share resources with it. The unit tests of
the shares (`project_access_test.go`) use a fake of the share routes.

The tests refuse to run against any host except `localhost`, `127.0.0.1` or
`::1`, and nothing in the repo contacts `issues.sandford.house` except
`make fetch-spec`.

The script stops if there is no `terraform` on `PATH` (and no
`TF_ACC_TERRAFORM_PATH`), because the testing library would otherwise download
one.

## CI

`.github/workflows/test.yml` runs on pull requests and on `main`: build, vet,
gofmt and unit tests; the generate check; and `make testacc`. On pull requests
only it also runs the release dry run (see Releases). The build and
generate jobs run on the org's self-hosted runner (`runs-on: self-hosted`).
The acceptance job runs on `ubuntu-latest` because it needs a Docker daemon,
which the self-hosted runners do not have (the Terraform CLI comes from
`setup-terraform`). Move it back to `self-hosted` once a runner has Docker.
The job fails if a `tfvikunja-acc-*` container is left behind.
