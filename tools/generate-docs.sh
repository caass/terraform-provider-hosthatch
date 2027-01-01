#!/usr/bin/env bash
# Generates docs/ from the provider's schema, as OpenTofu reports it.
#
# tfplugindocs only knows how to drive Terraform, so this exports the schema
# with tofu and hands it over under the address tfplugindocs looks for.
set -euo pipefail

cd "$(dirname "$0")"
root=$(cd .. && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

(cd "$root" && go build -o "$tmp/terraform-provider-hosthatch" .)

cat >"$tmp/tofurc" <<EOF
provider_installation {
  dev_overrides {
    "caass/hosthatch" = "$tmp"
  }
  direct {}
}
EOF
cp "$root/examples/provider/provider.tf" "$tmp/main.tf"

TF_CLI_CONFIG_FILE="$tmp/tofurc" tofu -chdir="$tmp" providers schema -json |
  jq '.provider_schemas |= with_entries(.key = "registry.terraform.io/hashicorp/hosthatch")' \
    >"$tmp/schema.json"

go tool tfplugindocs generate \
  --provider-dir "$root" --provider-name hosthatch --providers-schema "$tmp/schema.json"
