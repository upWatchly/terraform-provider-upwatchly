resource "upwatchly_healthcheck" "backup" {
  name                 = "Nightly backup"
  cron_expression      = "0 3 * * *"
  timezone             = "Europe/Paris"
  grace_period_seconds = 1800
}

output "backup_ping_url" {
  value     = upwatchly_healthcheck.backup.ping_url
  sensitive = true
}
