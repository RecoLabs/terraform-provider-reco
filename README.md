# Terraform Provider for Reco

Manage [Reco](https://www.reco.ai) configuration as code: users, roles, API keys, automation rules, posture checks, and threat detection policies.

Documentation is published on the [Terraform Registry](https://registry.terraform.io/providers/recolabs/reco/latest/docs).

## Requirements

- Terraform 1.8+ or OpenTofu 1.7+
- A Reco API key, created in the Reco platform under Settings → API Keys

## Usage

```hcl
terraform {
  required_providers {
    reco = {
      source  = "recolabs/reco"
      version = "~> 0.1"
    }
  }
}

provider "reco" {
  api_key  = var.reco_api_key
  base_url = var.reco_base_url
}

resource "reco_role" "soc_analyst" {
  name        = "SOC Analyst"
  permissions = ["PERM_ALERTS_READ", "PERM_EVENT_READ"]
}

resource "reco_user" "alice" {
  email_address = "alice@example.com"
  name          = "Alice Smith"
  user_roles    = [reco_role.soc_analyst.name]
}
```

`api_key` and `base_url` can also be supplied through the `RECO_API_KEY` and `RECO_BASE_URL` environment variables. `base_url` is the URL you use to sign in to the Reco platform and must use `https`.

## Resources

| Resource | Description |
|---|---|
| `reco_user` | Reco platform user |
| `reco_role` | Custom RBAC role |
| `reco_api_key` | API key |
| `reco_posture_check` | Posture check policy |
| `reco_compliance_framework` | Custom compliance framework with its controls |
| `reco_threat_detection_policy` | Behavioral threat detection policy |
| `reco_threat_detection_exclusion` | Threat detection alert suppression exclusion |
| `reco_automation_rule` | Automation rule that runs actions when an event matches |

## Data Sources

| Data Source | Description |
|---|---|
| `reco_users` | All users |
| `reco_roles` | All roles |
| `reco_api_keys` | All API keys (without secrets) |
| `reco_policies` | All threat detection policies |
| `reco_threat_detection_exclusions` | All threat detection alert suppression exclusions |
| `reco_posture_checks` | All posture checks |
| `reco_compliance_frameworks` | All compliance frameworks (metadata only; controls are empty) |
| `reco_integrations` | All connected integrations |

## Development

Requires Go (see `go.mod`).

```bash
make build     # build the provider binary
make test      # unit tests (offline, against a fake API; needs a terraform binary on PATH)
make cover     # unit tests with the race detector and the coverage gate CI enforces
make testacc   # acceptance tests against a live tenant (needs RECO_API_KEY and RECO_BASE_URL)
make sweep     # delete tf-acc-* objects leaked by interrupted acceptance runs
make generate  # regenerate docs/
make lint
```

### Testing

- **Unit tests** (`make test`) run the real provider against `internal/fakereco`, an in-memory fake
  of the Reco API, so they need no tenant or credentials. They cover the client (retries,
  pagination, filters), the provider configuration, and the create, read, update, import and drift
  behaviour of every resource and data source.
- **Acceptance tests** (`make testacc`, the `TestAcc*` tests) exercise the same flows end to end
  against a real tenant. They create objects named `tf-acc-*` and clean up after themselves;
  `make sweep` removes any that a killed run leaked. To try them without a tenant, run
  `go run ./internal/fakereco/cmd/fakereco` and point `RECO_BASE_URL` at the URL it prints, with
  `RECO_API_KEY=fake-api-key`.
- CI (`tf-provider-ci.yml` and `tf-provider-acceptance.yml` in the monorepo) runs both on every pull request
  that touches the provider. The acceptance workflow needs the `RECO_TERRAFORM_TEST_API_KEY` and
  `RECO_TERRAFORM_TEST_BASE_URL` secrets and is skipped, with a warning, when they are absent.

To run a local build with Terraform, point a `dev_overrides` block at your `GOBIN`:

```hcl
provider_installation {
  dev_overrides {
    "recolabs/reco" = "/path/to/go/bin"
  }
  direct {}
}
```

## Security

See [SECURITY.md](SECURITY.md) to report a vulnerability.

## License

[MPL-2.0](LICENSE)
