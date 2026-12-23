resource "upwatchly_alert_recipient" "operations" {
  name        = "Operations"
  channel     = "email"
  destination = "ops@example.com"
}

resource "upwatchly_alert_recipient" "chat" {
  name        = "On-call chat"
  channel     = "telegram"
  destination = "-1001234567890"
}
