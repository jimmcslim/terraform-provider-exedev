terraform {
  required_providers {
    exedev = {
      source  = "benjamin-lykins/exedev"
      version = "~> 0.1"
    }
  }
}

provider "exedev" {
  # Set via EXEDEV_TOKEN environment variable or directly here (sensitive)
  # token = "exe0...."
}

variable "manage_ssh_key" {
  description = "Set true only if your token allows ssh-key add/remove/rename commands"
  type        = bool
  default     = false
}

variable "ssh_public_key" {
  description = "Real SSH public key to upload when manage_ssh_key is true"
  type        = string
  default     = ""
}

# Manage an SSH key for API/CI access
resource "exedev_ssh_key" "ci" {
  count = var.manage_ssh_key && var.ssh_public_key != "" ? 1 : 0

  public_key = var.ssh_public_key
  name       = "ci-bot"
}

# Create a VM
resource "exedev_vm" "app" {
  name   = "my-app"
  image  = "ubuntu:22.04"
  cpu    = 2
  memory = "8GB"
  disk   = "20GB"
  tags   = ["app"]

  env = {
    APP_ENV = "production"
  }
}

variable "github_repository" {
  description = "owner/repo for a GitHub integration; needs the exe.dev GitHub App installed for the owner"
  type        = string
  default     = ""
}

# Give every VM tagged "app" access to one GitHub repository
resource "exedev_github_integration" "app" {
  count = var.github_repository != "" ? 1 : 0

  name       = "my-app-repo"
  repository = var.github_repository
  attach     = ["tag:app"]
}

# Adopt a VM made outside Terraform; this plans no change when the config matches it
# import {
#   to = exedev_vm.existing
#   id = "some-existing-vm"
# }
#
# resource "exedev_vm" "existing" {
#   name = "some-existing-vm"
#   tags = ["devbox"]
# }

# Look up an existing VM
# data "exedev_vm" "existing" {
#   name = "some-existing-vm"
# }

# output "app_hostname" {
#   description = "Hostname of the managed VM"
#   value       = exedev_vm.app.hostname
# }

# output "existing_hostname" {
#   description = "Hostname of the looked-up VM"
#   value       = data.exedev_vm.existing.hostname
# }
