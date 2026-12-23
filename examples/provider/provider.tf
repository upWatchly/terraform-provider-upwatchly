terraform {
  required_providers {
    upwatchly = {
      source  = "upwatchly/upwatchly"
      version = "~> 0.1"
    }
  }
}

# Reads the key from the UPWATCHLY_API_KEY environment variable.
provider "upwatchly" {}
