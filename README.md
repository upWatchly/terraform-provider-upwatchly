# Terraform Provider for Upwatchly

Manage [Upwatchly](https://upwatchly.com) monitors, healthchecks, domains, servers and alert recipients with Terraform.

```hcl
terraform {
  required_providers {
    upwatchly = {
      source  = "upwatchly/upwatchly"
      version = "~> 0.1"
    }
  }
}

provider "upwatchly" {} # UPWATCHLY_API_KEY

resource "upwatchly_monitor" "website" {
  name    = "Website"
  url     = "https://example.com"
  regions = ["EU"]
  http    = {}
}
```

See [docs](docs/index.md) for key permissions, resources and import, and [examples/complete](examples/complete/main.tf) for a larger configuration.

## Development

Requires Go 1.26 and Terraform 1.5 or later.

```sh
make test      # tests against a mock API, no key needed
make generate  # update docs/
make testacc   # creates and deletes real resources, needs UPWATCHLY_API_KEY
```

To release, push a tag such as `v0.1.0`.
