# vikunja_api_token (resource)

An API token of a Vikunja user, made in one of two modes. Set exactly one; both,
or neither, fails at plan time.

- **Login mode** (`username` and `password`): the token belongs to that user. The
  provider logs in as the user and calls `PUT /api/v1/tokens`. This is the mode
  of v0.2.0 and it behaves as before.
- **Bot mode** (`bot_id`): the token belongs to a bot user that the provider's
  own user owns (`vikunja_bot_user`). The provider makes it with its own
  credential: `POST /api/v2/tokens` with `owner_id` set to the bot. There is no
  login as the bot and no password. The provider must be configured with
  `username` and `password`: Vikunja refuses `/tokens` and `/user/bots` to an API
  token. See the README, section `vikunja_api_token`.

## Examples

```hcl
# Bot mode.
resource "vikunja_bot_user" "hermes" {
  username = "bot-hermes"
}

resource "vikunja_api_token" "hermes" {
  bot_id      = vikunja_bot_user.hermes.id
  title       = "hermes"
  permissions = { tasks = ["read_all", "update"], projects = ["read_all"] }
  expires_at  = "2027-12-31T23:59:59Z"
}

# Login mode.
resource "vikunja_api_token" "ci" {
  username    = "ci-user"
  password    = var.ci_password
  title       = "ci"
  permissions = { tasks = ["read_all"] }
  expires_at  = "2027-12-31T23:59:59Z"
}

output "hermes_token" {
  value     = vikunja_api_token.hermes.token
  sensitive = true
}
```

## Arguments

- `bot_id` (number, optional): bot mode. The numeric id of the bot user, for
  example `vikunja_bot_user.x.id`. The provider's user must own the bot. Not
  together with `username` or `password`. Changing it replaces the token.
- `username` (string, optional): login mode. The user to log in as; the token
  belongs to this user. Needs `password`; not together with `bot_id`.
- `password` (string, optional, sensitive): login mode. The password of that
  user.
- `title` (string, required): title of the token.
- `permissions` (map of sets of strings, required): route group to permissions,
  for example `{ tasks = ["read_all", "update"] }`. The keys are those of
  `GET /api/v1/routes`. At least one group.
- `expires_at` (string, required): RFC 3339 timestamp. Vikunja refuses a token
  without an expiry, and the token stops working at that time.

## Attributes

- `id` (number): numeric id of the token.
- `token` (string, sensitive): the token value, to be sent as
  `Authorization: Bearer <token>`. Vikunja shows it only when it creates the
  token; it is kept in the Terraform state.

## Changes, import and deletion

Vikunja cannot change a token, so changing any argument replaces it: a new
value, and the old one answers 401 from then on. There is no import (the value
cannot be read again). Read checks that the token is still listed (in bot mode:
`GET /api/v2/tokens?owner_id=<bot>`); a token that is gone, or whose bot is gone,
disappears from the state and the next plan creates a new one. Deleting the bot
deletes its tokens.

In bot mode a refused list (HTTP 403) is settled by the list of your own bots: a
bot that is not yours any more counts as gone; a bot that is still yours makes
it an error, so a wrong credential never drops a token from the state.
