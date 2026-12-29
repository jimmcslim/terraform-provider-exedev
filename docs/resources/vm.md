# exedev_vm Resource

Manages a virtual machine on [exe.dev](https://exe.dev).

## Example Usage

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

## Argument Reference

* `name` - (Optional) VM name. Auto-generated if omitted. Renamed in place with `rename`.
* `image` - (Optional) Container image (e.g. `ubuntu:22.04`). Read back from exe.dev. Changing it to a different image forces replacement; `docker.io/`, `library/` and `:latest` are ignored when comparing, so `ubuntu` and `docker.io/library/ubuntu:latest` are the same image.
* `cpu` - (Optional) Number of CPUs. Read back from exe.dev. Resized in place.
* `memory` - (Optional) Memory, e.g. `8GB`. Read back from exe.dev. Resized in place.
* `disk` - (Optional) Disk size, e.g. `20GB`. Read back from exe.dev. Grown in place; a smaller size is a plan error, because exe.dev can't shrink a disk (use `terraform apply -replace` to rebuild the VM instead).
* `tags` - (Optional) Set of tags, without `#`. An integration attached to `tag:<name>` reaches every VM with that tag. Updated in place with `tag` and `tag -d`. When set, it is the whole list, so a tag added outside Terraform shows in the plan as one to remove; when omitted, tags are read but not managed.
* `integrations` - (Optional) Set of integration names attached to this VM directly, as `vm:<name>`, the way `new --integration` attaches them. Attachments through a tag or `auto:all` aren't listed here. Updated in place with `integrations attach`/`detach`. When omitted, they're read but not managed. Manage each `vm:` attachment either here or in the integration's own `attach`, not both, or the two will undo each other.
* `command` - (Optional) Container start command: `auto`, `none`, or a custom command. See [creation-time settings](#creation-time-settings).
* `env` - (Optional) Map of environment variables. See [creation-time settings](#creation-time-settings).
* `setup_script` - (Optional) Script to run on first boot (max 10 KiB). See [creation-time settings](#creation-time-settings).

Sizes are binary and case-insensitive: `20`, `20G`, `20GB` and `20GiB` all mean 20 GiB, and `512MB` is 512 MiB. Another spelling of the current size isn't a change: it updates state without a `resize`.

### Creation-time settings

exe.dev takes `command`, `env` and `setup_script` only when it creates a VM, and `ls` doesn't report them. So:

* Changing one that Terraform set forces replacement.
* Setting one on a VM whose state has none, such as an imported VM, records it in state without sending anything, with a warning in the plan.
* Removing one from the config only removes it from state.

## Attribute Reference

* `id` - VM name (same as `name`).
* `hostname` - Public hostname (e.g. `my-vm.exe.xyz`).
* `status` - Current VM status.
* `region` - Region where the VM is running.

## Import

VMs can be imported by name:

```shell
terraform import exedev_vm.web my-web-server
```

or with an import block:

```hcl
import {
  to = exedev_vm.web
  id = "my-web-server"
}
```

Import reads the image, CPU count, memory, disk, tags and direct integrations, so a config that matches the VM plans no change. Write sizes as whole GB to match what is read back (e.g. `25GB` for a 26843545600-byte disk); another spelling of the same size plans an in-place update that sends nothing. Importing never plans a replacement because of `command`, `env` or `setup_script`.
