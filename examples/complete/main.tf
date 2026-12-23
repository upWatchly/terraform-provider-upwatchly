terraform {
  required_providers {
    upwatchly = {
      source  = "upwatchly/upwatchly"
      version = "~> 0.1"
    }
  }
}

provider "upwatchly" {}

resource "upwatchly_alert_recipient" "operations" {
  name        = "Operations"
  channel     = "email"
  destination = "ops@example.com"
}

resource "upwatchly_domain" "main" {
  domain_name         = "example.com"
  alert_recipient_ids = [upwatchly_alert_recipient.operations.id]
}

resource "upwatchly_monitor" "website" {
  name                = "Website"
  url                 = "https://example.com/health"
  regions             = ["EU"]
  interval_seconds    = 300
  linked_domain_id    = upwatchly_domain.main.id
  alert_recipient_ids = [upwatchly_alert_recipient.operations.id]
  http                = {}
}
