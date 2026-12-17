# vikunja_bot_user (resource)

A Vikunja bot user: an account for automation (scripts, CI, agents) that has no
email and no password and cannot log in. It is Vikunja's native bot feature
(`/api/v2/user/bots`, Vikunja 2.4.0 and later; the acceptance tests run it
against 2.8.0), not a user made with `vikunja_user`.

The bot is owned by the user the provider logged in as. Only that user can read,
change or delete the bot and make API tokens for it (see `vikunja_api_token`
with `bot_id`). If the owner is deleted, the bot goes with it.

## Credential of the provider

The bot routes need a **logged-in user**: configure the provider with `username`
and `password`. An API token (`api_token`) is refused by Vikunja (HTTP 401), even
one that has every route-group permission. No Vikunja Pro licence is needed. See
the README, section `vikunja_bot_user`, for how this was established.

## Example

```hcl
resource "vikunja_bot_user" "hermes" {
  username = "bot-hermes"
  name     = "Hermes"
}
```

(also in `examples/resources/vikunja_bot_user/resource.tf`)

## Arguments

- `username` (string, required): must start with `bot-` and have at least one
  more character; Vikunja reserves the prefix for bots. A configuration with
  another prefix fails at plan time. At most 250 characters. Updated in place.
- `name` (string, optional): full name of the bot. If it is not set, the value
  Vikunja gives the bot (its user name) is kept. Updated in place.
- `disabled` (bool, optional, default `false`): `true` sets the bot's status to
  2 (disabled), `false` to 0 (active). Updated in place. A bot cannot be created
  disabled: the provider creates it and then disables it.

## Attributes

- `id` (number): numeric id of the bot user.
- `owner_id` (number): id of the user that owns the bot.

## Import

Import id: the numeric bot user id. Only the bots the provider's user owns can
be imported.

```sh
terraform import vikunja_bot_user.hermes 7
```

Anything that is not a positive number fails with an "Invalid import id" error.

## Changes and deletion

Everything is updated in place with `PUT /api/v2/user/bots/{bot}` (user name,
name and status are sent together). Destroying the resource deletes the bot with
everything that belongs to it, including its API tokens.

A bot that was deleted outside Terraform disappears from the state on the next
refresh. Vikunja documents 403 for a bot that you cannot read and says nothing
about one that does not exist, so on a 404 or 403 the provider looks for the id
in `GET /api/v2/user/bots` (the bots you own): a bot that is not listed is
treated as gone, a listed one is answered from the list.
