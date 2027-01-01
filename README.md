# OpenTofu provider for HostHatch

Manage [HostHatch](https://hosthatch.com) resources with [OpenTofu](https://opentofu.org).

Early development: only SSH keys and product lookups are supported so far, and nothing has been released yet.

## Usage

```hcl
terraform {
  required_providers {
    hosthatch = {
      source = "caass/hosthatch"
    }
  }
}

provider "hosthatch" {
  project = "my-project" # or HOSTHATCH_PROJECT
}

resource "hosthatch_ssh_key" "laptop" {
  name       = "laptop"
  public_key = file("~/.ssh/id_ed25519.pub")
}
```

Create an API key on your [HostHatch profile page](https://console.hosthatch.com/users/profile/)
and set it as `HOSTHATCH_API_KEY`. See [`docs/`](docs/) for the full reference.

## Development

You need [Go](https://go.dev), [OpenTofu](https://opentofu.org) and [jq](https://jqlang.org).

| Command | What it does |
|---|---|
| `make test` | Unit tests |
| `make testacc` | Runs the provider through `tofu` against an in-memory fake of the API. No API key needed, and nothing is ordered |
| `make testlive` | Runs the provider against the real API. See below |
| `make lint` | Runs golangci-lint |
| `make generate` | Formats the examples and regenerates `docs/` |

- `internal/hosthatch`: the API client
- `internal/hosthatch/hosthatchtest`: the fake API
- `internal/provider`: the provider itself
- `openapi.json`: the version of HostHatch's API description this is written against

### Live tests

`make testlive` creates, changes and deletes real SSH keys. An API key can do
whatever its user can in every project they belong to, so use a separate
HostHatch user who is a **member** (not an owner or admin) of a single project
kept for testing. Members can't order or cancel servers. The tests refuse to run
with a key that can reach more than that.

```shell
export HOSTHATCH_PROJECT=terraform-provider-hosthatch
HOSTHATCH_API_KEY="$(op read 'op://...')" make testlive
```

On GitHub, the "Live tests" workflow runs them weekly and on demand, with
`HOSTHATCH_API_KEY` (a secret) and `HOSTHATCH_PROJECT` (a variable) from the
`hosthatch-live` environment.

Development happens on [Codeberg](https://codeberg.org/caass/terraform-provider-hosthatch).
The GitHub repository is a mirror that builds the releases.
