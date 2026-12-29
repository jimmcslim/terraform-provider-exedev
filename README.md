# terraform-provider-exedev 

A Terraform provider for managing [exe.dev](https://exe.dev) resources via the [HTTPS API](https://exe.dev/docs/https-api).

## Requirements

- Terraform >= 1.0
- Go >= 1.22 (to build from source)

## Authentication

The provider authenticates using a Bearer token signed with your SSH private key.

### Generate a token

The provider requires a token with permissions to run `ls`, `new`, `rm`, `rename`, `resize`, `tag`, `ssh-key list`, `ssh-key add`, `ssh-key remove`, and `ssh-key rename`, plus `integrations list`, `integrations add`, `integrations edit`, `integrations rename`, `integrations attach`, `integrations detach` and `integrations remove` for `exedev_integration` and `exedev_github_integration`. `exedev_vm` also uses `integrations list` to read the integrations attached to a VM, and `integrations attach`/`detach` to change them; without `integrations list` it keeps the VM's `integrations` from state. The default `exe0` token only includes a limited set — you must explicitly specify `cmds`:

```bash
# Add a dedicated API key (optional but recommended for revocability)
ssh-keygen -t ed25519 -C terraform -f ~/.ssh/exe_dev_terraform
cat ~/.ssh/exe_dev_terraform.pub | ssh exe.dev ssh-key add

# Generate the token with required permissions
export PERMISSIONS='{"cmds":["ls","new","rm","rename","resize","tag","ssh-key list","ssh-key add","ssh-key remove","ssh-key rename","integrations list","integrations add","integrations edit","integrations rename","integrations attach","integrations detach","integrations remove"]}'
export PAYLOAD=$(printf '%s' "$PERMISSIONS" | base64 | tr -d '\n=' | tr '+/' '-_')
export SIG=$(printf '%s' "$PERMISSIONS" | ssh-keygen -Y sign -f ~/.ssh/exe_dev_terraform -n v0@exe.dev)
export SIGBLOB=$(echo "$SIG" | sed '1d;$d' | tr -d '\n=' | tr '+/' '-_')
export EXEDEV_TOKEN="exe0.$PAYLOAD.$SIGBLOB"
```

Alternatively, use `ssh-key generate-api-key` (requires an interactive SSH session):

```bash
ssh exe.dev ssh-key generate-api-key --label=terraform --exp=365d
```

## Provider Configuration

```hcl
terraform {
  required_providers {
    exedev = {
      source  = "benjamin-lykins/exedev"
      version = "~> 0.1"
    }
  }
}

provider "exedev" {
  # token can also be set via the EXEDEV_TOKEN environment variable
  token = var.exedev_token
}
```

## Resources

### `exedev_vm`

Manages an exe.dev virtual machine. See [docs/resources/vm.md](docs/resources/vm.md).

```hcl
resource "exedev_vm" "web" {
  name   = "my-web-server"
  image  = "ubuntu:22.04"
  cpu    = 2
  memory = "8GB"
  disk   = "20GB"
  tags   = ["prod", "web"]

  env = {
    APP_ENV = "production"
    PORT    = "8080"
  }

  integrations = ["tailscale-wif"]
}

output "hostname" {
  value = exedev_vm.web.hostname
}
```

**Arguments:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `name` | string | No | VM name. Auto-generated if omitted. Renamed in place. |
| `image` | string | No | Container image (e.g. `ubuntu:22.04`). Read back. A different image forces replacement. |
| `cpu` | number | No | CPUs. Read back. Resized in place. |
| `memory` | string | No | Memory (e.g. `8GB`). Read back. Resized in place. |
| `disk` | string | No | Disk size (e.g. `20GB`). Read back. Grown in place; shrinking is a plan error. |
| `tags` | set(string) | No | VM tags. Read back. Updated in place with `tag`/`tag -d`. |
| `integrations` | set(string) | No | Integrations attached as `vm:<name>`. Read back. Updated in place. |
| `command` | string | No | Container start command. Creation-time setting. |
| `env` | map(string) | No | Environment variables. Creation-time setting. |
| `setup_script` | string | No | Script to run on first boot. Creation-time setting. |

exe.dev can't report creation-time settings. Changing one that Terraform set forces replacement; setting one on an imported VM only records it in state.

Sizes are binary: `20`, `20G` and `20GB` all mean 20 GiB.

**Computed attributes:**
| Name | Description |
|------|-------------|
| `id` | VM name (same as `name`). |
| `hostname` | Public hostname (e.g. `my-vm.exe.xyz`). |
| `status` | Current VM status. |
| `region` | Region where the VM is running. |

### `exedev_ssh_key`

Manages an SSH key associated with your exe.dev account.

```hcl
resource "exedev_ssh_key" "ci" {
  public_key = "ssh-ed25519 AAAA... ci-bot"
  name       = "ci-bot"
}
```

**Arguments:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `public_key` | string | Yes | Full SSH public key string. Forces replacement if changed. |
| `name` | string | No | Key name. Defaults to the public key comment. Can be renamed in-place. |

**Computed attributes:**
| Name | Description |
|------|-------------|
| `id` | Key name. |
| `fingerprint` | SHA256 fingerprint of the key. |

### `exedev_integration`

Manages an Identity Federation (`wif`) integration. Attached VMs mint short-lived OIDC tokens; the relying party trusts the computed `issuer` and `subject`.

```hcl
resource "exedev_integration" "tailscale" {
  name     = "tailscale-wif"
  consumer = "tailscale"
  audience = "api.tailscale.com/${var.tailscale_client_id}"
  metadata = {
    client_id = var.tailscale_client_id
  }
  attach = ["tag:vm-exe-dev"]
}
```

**Arguments:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `name` | string | Yes | Integration name. Renamed in place. |
| `audience` | string | Yes | `aud` claim of minted tokens. Updated in place. |
| `consumer` | string | No | Relying party (`tailscale`, `aws`, `gcp`, …). Forces replacement if changed. |
| `metadata` | map(string) | No | Values the VM reads from `/metadata`. Updated in place. |
| `attach` | set(string) | No | `vm:<name>`, `tag:<name>` or `auto:all`. Updated in place. |
| `team` | bool | No | Team integration. Forces replacement if changed. |
| `comment` | string | No | Free-form comment. |

**Computed attributes:**
| Name | Description |
|------|-------------|
| `id` | Integration name. |
| `kind` | Always `wif`. |
| `issuer_id` | User- or team-scoped issuer ID. |
| `issuer` | OIDC issuer URL (`https://exe.dev/issuer/<issuer_id>`). |
| `subject` | `sub` claim of minted tokens. |

### `exedev_github_integration`

Manages a GitHub integration for one repository. See [docs/resources/github_integration.md](docs/resources/github_integration.md).

```hcl
resource "exedev_github_integration" "blog" {
  name       = "blog"
  repository = "ghuser/blog"
  attach     = ["tag:devbox"]
}
```

**Arguments:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `name` | string | Yes | Integration name. Renamed in place. |
| `repository` | string | Yes | `owner/repo`. Same owner: updated in place. Another owner forces replacement. |
| `attach` | set(string) | No | `vm:<name>`, `tag:<name>` or `auto:all`. Updated in place. |
| `readonly` | bool | No | Reads only, for the API and git. Updated in place. |
| `act_as_user` | bool | No | Act as your GitHub user, not the exe.dev app. Personal integrations only. Updated in place. |
| `comment` | string | No | Free-form comment. |
| `team` | bool | No | Team integration. Forces replacement if changed. |

## Data Sources

### `exedev_vm`

Reads information about an existing VM.

```hcl
data "exedev_vm" "existing" {
  name = "my-existing-vm"
}

output "existing_hostname" {
  value = data.exedev_vm.existing.hostname
}
```

## Import

VMs, SSH keys and integrations can be imported by name (prefix `team/` for a team integration):

```bash
terraform import exedev_vm.web my-web-server
terraform import exedev_ssh_key.ci ci-bot
terraform import exedev_integration.tailscale tailscale-wif
terraform import exedev_github_integration.blog blog
```

Importing a VM reads its image, sizes, tags and direct integrations, so a matching config plans no change, and it never plans a replacement.

## Building from source

```bash
go build -o terraform-provider-exedev .
mkdir -p ~/.terraform.d/plugins/registry.terraform.io/benjamin-lykins/exedev/0.1.0/darwin_arm64/
cp terraform-provider-exedev ~/.terraform.d/plugins/registry.terraform.io/benjamin-lykins/exedev/0.1.0/darwin_arm64/
```

## Testing

```bash
go test ./...                                 # unit tests
TF_ACC=1 EXEDEV_TOKEN=exe0... go test ./internal/provider -run TestAcc -v   # acceptance tests (real account)
```

The unit tests include plans and applies through Terraform against an in-memory exe.dev, seeded with JSON recorded from a real account. They need a Terraform CLI on `PATH` or in `TF_ACC_TERRAFORM_PATH`, and are skipped without one.

Acceptance tests create, edit, rename and remove a `tf-acc-*` integration, attached to `EXEDEV_ACC_ATTACH_TAG` (default `tag:tf-acc-exedev`). The token needs the `integrations …` commands listed above. Others are opt-in:

| Variable | Test |
|----------|------|
| `EXEDEV_ACC_IMPORT_VM=<vm>` | Plans an import of an existing VM and fails on any change. Read-only. `EXEDEV_ACC_IMPORT_VM_CONFIG` sets the resource body (default: the name only). |
| `EXEDEV_ACC_VM=1` | Creates, tags, resizes, renames and removes a throwaway `tf-acc-*` VM. |
| `EXEDEV_ACC_GITHUB_REPO=owner/repo` | Creates, edits and removes a `tf-acc-*` GitHub integration. `EXEDEV_ACC_GITHUB_REPO2` names another repository of the same owner to test an in-place change. |
