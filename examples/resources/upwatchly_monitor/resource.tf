resource "upwatchly_monitor" "website" {
  name             = "Website"
  url              = "https://example.com/health"
  regions          = ["EU"]
  interval_seconds = 300

  http = {
    assertions = [{
      source   = "response_time"
      operator = "lt"
      value    = "2000"
    }]
  }
}

resource "upwatchly_monitor" "database" {
  name    = "Database port"
  url     = "db.example.com"
  regions = ["EU"]

  tcp = {
    port = 5432
  }
}

resource "upwatchly_monitor" "gateway" {
  name    = "Gateway"
  url     = "gateway.example.com"
  regions = ["EU"]
  ping    = {}
}
