package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// These acceptance tests are opt-in, each by its own variable, on top of
// TF_ACC=1 and EXEDEV_TOKEN:
//
//   EXEDEV_ACC_IMPORT_VM=<vm>   Plans an import of an existing VM, read-only:
//                               it applies nothing and never destroys. Set
//                               EXEDEV_ACC_IMPORT_VM_CONFIG to the resource
//                               body to plan against (default: name only).
//   EXEDEV_ACC_VM=1             Creates, tags, resizes, renames and removes a
//                               throwaway tf-acc-* VM. Needs "new", "tag",
//                               "resize", "rename" and "rm".
//   EXEDEV_ACC_GITHUB_REPO=o/r  Creates, edits and removes a tf-acc-* GitHub
//                               integration for that repository. Set
//                               EXEDEV_ACC_GITHUB_REPO2 to another repository
//                               of the same owner to test an in-place change.

func testAccRequire(t *testing.T, env string) string {
	t.Helper()
	v := os.Getenv(env)
	if v == "" {
		t.Skipf("set %s to run this test", env)
	}
	return v
}

// Importing a running VM must never plan a replacement or any change.
func TestAccVMImportPlansNoChange(t *testing.T) {
	vm := testAccRequire(t, "EXEDEV_ACC_IMPORT_VM")
	body := os.Getenv("EXEDEV_ACC_IMPORT_VM_CONFIG")
	if body == "" {
		body = fmt.Sprintf("name = %q", vm)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:   vmImportPlanConfig(vm, body),
			PlanOnly: true,
		}},
	})
}

func vmImportPlanConfig(vm, body string) string {
	return fmt.Sprintf(`
import {
  to = exedev_vm.imported
  id = %q
}
resource "exedev_vm" "imported" {
  %s
}`, vm, body)
}

func TestAccVMResource(t *testing.T) {
	testAccRequire(t, "EXEDEV_ACC_VM")
	name := "tf-acc-" + acctest.RandStringFromCharSet(8, acctest.CharSetAlphaNum)
	const addr = "exedev_vm.test"
	cfg := func(name, disk string, cpu int, tags string) string {
		return fmt.Sprintf(`
resource "exedev_vm" "test" {
  name = %q
  disk = %q
  cpu  = %d
  tags = %s
}`, name, disk, cpu, tags)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg(name, "20GB", 2, `["tf-acc-a"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "tags.#", "1"),
					resource.TestCheckResourceAttr(addr, "disk", "20GB"),
					resource.TestCheckResourceAttrSet(addr, "image"),
					resource.TestCheckResourceAttrSet(addr, "memory"),
				),
			},
			{
				Config: cfg(name+"-r", "25GB", 2, `["tf-acc-b", "tf-acc-c"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", name+"-r"),
					resource.TestCheckResourceAttr(addr, "disk", "25GB"),
					resource.TestCheckTypeSetElemAttr(addr, "tags.*", "tf-acc-b"),
					resource.TestCheckTypeSetElemAttr(addr, "tags.*", "tf-acc-c"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     name + "-r",
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccGitHubIntegrationResource(t *testing.T) {
	repo := testAccRequire(t, "EXEDEV_ACC_GITHUB_REPO")
	repo2 := os.Getenv("EXEDEV_ACC_GITHUB_REPO2")
	if repo2 == "" {
		repo2 = repo
	}
	name := "tf-acc-" + acctest.RandStringFromCharSet(8, acctest.CharSetAlphaNum)
	const addr = "exedev_github_integration.test"
	cfg := func(name, repo string, readonly, attach bool) string {
		attachLine := ""
		if attach {
			attachLine = fmt.Sprintf("attach = [%q]", testAccAttachTag())
		}
		return fmt.Sprintf(`
resource "exedev_github_integration" "test" {
  name       = %q
  repository = %q
  readonly   = %t
  comment    = "terraform acceptance test"
  %s
}`, name, repo, readonly, attachLine)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg(name, repo, true, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "repository", repo),
					resource.TestCheckResourceAttr(addr, "readonly", "true"),
					resource.TestCheckResourceAttr(addr, "attach.#", "1"),
				),
			},
			// Repository (same owner), readonly, name and attachments change in place.
			{
				Config: cfg(name+"-r", repo2, false, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", name+"-r"),
					resource.TestCheckResourceAttr(addr, "repository", repo2),
					resource.TestCheckResourceAttr(addr, "readonly", "false"),
					resource.TestCheckNoResourceAttr(addr, "attach.#"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     name + "-r",
				ImportStateVerify: true,
			},
		},
	})
}
