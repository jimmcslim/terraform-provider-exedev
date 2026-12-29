# exedev_github_integration Resource

Manages an exe.dev [GitHub integration](https://exe.dev/docs/integrations-github) for one repository. A VM the integration is attached to reaches the repository through `https://github.int.exe.xyz/<owner>/<repo>.git`, and the `gh` CLI with `GH_HOST=github.int.exe.xyz`, without a GitHub token on the VM.

Your GitHub account must already be linked to exe.dev, with the exe.dev GitHub App installed for the repository's owner. Terraform doesn't do that part.

## Example Usage

```hcl
resource "exedev_vm" "devbox" {
  name = "my-devbox"
  tags = ["devbox"]
}

resource "exedev_github_integration" "blog" {
  name       = "blog"
  repository = "ghuser/blog"
  attach     = ["tag:devbox"]
}

resource "exedev_github_integration" "docs_readonly" {
  name       = "docs"
  repository = "ghuser/docs"
  readonly   = true
  attach     = ["vm:${exedev_vm.devbox.name}"]
}
```

## Argument Reference

* `name` - (Required) Integration name. Renamed in place with `integrations rename`.
* `repository` - (Required) GitHub repository as `owner/repo`. Another repository of the same owner is set in place with `integrations edit --repository`. A repository of another owner forces replacement, since it can need a different GitHub App installation. Owner and repository names are compared case-insensitively, as GitHub does.
* `attach` - (Optional) Set of attachment specs: `vm:<name>`, `tag:<name>` or `auto:all`. Team integrations only accept `tag:<name>`. Updated in place with `integrations attach`/`detach`. The set is the whole list: an attachment made outside Terraform shows in the plan as one to detach, and nothing is detached without appearing there.
* `readonly` - (Optional) Allow reads but not writes, for both the API and git. Defaults to `false`. Updated in place.
* `act_as_user` - (Optional) Authenticate as your GitHub user instead of the exe.dev GitHub App, so pushes, reviews and merges are yours too. Not available on team integrations. Defaults to `false`. Updated in place.
* `comment` - (Optional) Free-form comment. Updated in place.
* `team` - (Optional) Create a team integration. Defaults to `false`. Changing this forces replacement.

An edit sends only the fields that change; exe.dev keeps the rest.

## Attribute Reference

* `id` - Integration name.

## Import

GitHub integrations can be imported by name. Prefix the name with `team/` for a team integration:

```shell
terraform import exedev_github_integration.blog blog
terraform import exedev_github_integration.shared team/shared
```
