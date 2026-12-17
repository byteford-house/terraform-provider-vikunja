resource "vikunja_bot_user" "hermes" {
  username = "bot-hermes" # must start with "bot-"
  name     = "Hermes"     # optional
  disabled = false        # optional; true disables the bot (status 2)
}

# A token for that bot, made with the provider's own login (no bot password).
resource "vikunja_api_token" "hermes" {
  bot_id      = vikunja_bot_user.hermes.id
  title       = "hermes"
  permissions = { tasks = ["read_all", "update"] }
  expires_at  = "2027-12-31T23:59:59Z"
}
