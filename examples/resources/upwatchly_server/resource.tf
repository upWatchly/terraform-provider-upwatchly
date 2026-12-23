resource "upwatchly_server" "web" {
  name                    = "web-1"
  disk_threshold_percent  = 80
  disk_alert_muted_mounts = ["/boot"]
}

output "web_agent_token" {
  value     = upwatchly_server.web.agent_token
  sensitive = true
}
