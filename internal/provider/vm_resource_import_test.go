package provider

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const dev01Addr = "exedev_vm.dev01"

// dev01Config is mcslim-dev01 written out as the homelab would, imported
// with an import block. extra is added inside the resource.
func dev01Config(extra string) string {
	return fmt.Sprintf(`
import {
  to = exedev_vm.dev01
  id = "mcslim-dev01"
}

resource "exedev_vm" "dev01" {
  name         = "mcslim-dev01"
  image        = "boldsoftware/exeuntu"
  cpu          = 2
  memory       = "8GB"
  disk         = "25GB"
  tags         = ["devbox"]
  integrations = ["tailscale-wif"]
%s
}
`, extra)
}

// noWrites fails if the fake received a command that changes something.
func noWrites(f *fakeExeDev) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if w := f.writes(); len(w) > 0 {
			return fmt.Errorf("expected no changes to exe.dev, got %q", w)
		}
		return nil
	}
}

// wroteExactly fails unless the fake received exactly these changing commands.
func wroteExactly(f *fakeExeDev, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.writes(); !slices.Equal(got, want) {
			return fmt.Errorf("commands sent\n got: %q\nwant: %q", got, want)
		}
		return nil
	}
}

// Importing the running devbox with a config that matches it plans no change.
func TestVMImportMatchingConfigPlansNoChange(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{{
			Config: dev01Config(""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(dev01Addr, plancheck.ResourceActionNoop)},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				noWrites(f),
				resource.TestCheckResourceAttr(dev01Addr, "hostname", "mcslim-dev01.exe.xyz"),
				resource.TestCheckResourceAttr(dev01Addr, "region", "syd"),
				resource.TestCheckResourceAttr(dev01Addr, "disk", "25GB"),
				resource.TestCheckResourceAttr(dev01Addr, "memory", "8GB"),
				resource.TestCheckResourceAttr(dev01Addr, "tags.#", "1"),
				resource.TestCheckTypeSetElemAttr(dev01Addr, "integrations.*", "tailscale-wif"),
			),
		}},
	})
}

// Importing with only a name, and nothing else in the config, also plans no
// change: every argument the API reports is computed when omitted.
func TestVMImportBareConfigPlansNoChange(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{{
			Config: `
import {
  to = exedev_vm.dev01
  id = "mcslim-dev01"
}
resource "exedev_vm" "dev01" {
  name = "mcslim-dev01"
}`,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(dev01Addr, plancheck.ResourceActionNoop)},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				noWrites(f),
				resource.TestCheckResourceAttr(dev01Addr, "image", "boldsoftware/exeuntu"),
				resource.TestCheckResourceAttr(dev01Addr, "cpu", "2"),
				resource.TestCheckResourceAttr(dev01Addr, "disk", "25GB"),
			),
		}},
	})
}

// The settings exe.dev can't report (env, command, setup_script) and other
// spellings of the image and sizes plan an in-place update that sends
// nothing, never a replacement.
func TestVMImportCreateOnlySettingsNeverReplace(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	cfg := strings.NewReplacer(
		`"boldsoftware/exeuntu"`, `"docker.io/boldsoftware/exeuntu:latest"`,
		`"25GB"`, `"25G"`,
		`"8GB"`, `"8"`,
	).Replace(dev01Config(`
  command      = "auto"
  setup_script = "#!/bin/sh\necho hi\n"
  env = {
    APP_ENV = "homelab"
  }
`))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(dev01Addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					noWrites(f),
					resource.TestCheckResourceAttr(dev01Addr, "env.APP_ENV", "homelab"),
					resource.TestCheckResourceAttr(dev01Addr, "command", "auto"),
					resource.TestCheckResourceAttr(dev01Addr, "disk", "25G"),
					resource.TestCheckResourceAttr(dev01Addr, "image", "docker.io/boldsoftware/exeuntu:latest"),
				),
			},
			// The next plan is empty: the refresh keeps the config's spellings.
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			// Removing them from the config only forgets them.
			{
				Config: dev01Config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(dev01Addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					noWrites(f),
					resource.TestCheckNoResourceAttr(dev01Addr, "env.%"),
				),
			},
		},
	})
}

// Rename, resize, tags and direct integrations all update in place, with the
// commands exe.dev documents.
func TestVMInPlaceUpdates(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	changed := strings.NewReplacer(
		`name         = "mcslim-dev01"`, `name         = "mcslim-dev02"`,
		`cpu          = 2`, `cpu          = 4`,
		`"8GB"`, `"16GB"`,
		`"25GB"`, `"50GB"`,
		`tags         = ["devbox"]`, `tags         = ["agentic", "homelab"]`,
		`integrations = ["tailscale-wif"]`, `integrations = ["agilewallaby-ha"]`,
	).Replace(dev01Config(""))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{
			{Config: dev01Config(""), Check: noWrites(f)},
			{
				PreConfig: f.resetCommands,
				Config:    changed,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(dev01Addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					wroteExactly(f,
						"rename mcslim-dev01 mcslim-dev02",
						"resize mcslim-dev02 --cpu=4 --memory=16GB --disk=50GB",
						"tag -d mcslim-dev02 devbox",
						"tag mcslim-dev02 agentic homelab",
						"integrations detach tailscale-wif vm:mcslim-dev02",
						"integrations attach agilewallaby-ha vm:mcslim-dev02",
					),
					resource.TestCheckResourceAttr(dev01Addr, "id", "mcslim-dev02"),
					resource.TestCheckResourceAttr(dev01Addr, "hostname", "mcslim-dev02.exe.xyz"),
					resource.TestCheckResourceAttr(dev01Addr, "tags.#", "2"),
				),
			},
			{
				Config: changed,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A tag or a direct attachment made outside Terraform shows in the plan,
// when the config manages that list.
func TestVMOutOfBandChangesShowInPlan(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{
			{Config: dev01Config("")},
			{
				PreConfig: func() {
					f.mutate(func(f *fakeExeDev) {
						f.vms["mcslim-dev01"]["tags"] = []string{"devbox", "manual"}
						gh := f.findIntegration("agilewallaby-ha", false)
						gh["attachments"] = append(attachments(gh), "vm:mcslim-dev01")
					})
				},
				Config:             dev01Config(""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// A smaller disk is a plan error, never a replacement.
func TestVMDiskShrinkIsAPlanError(t *testing.T) {
	requireTerraform(t)
	_, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{
			{Config: dev01Config("")},
			{
				Config:      strings.Replace(dev01Config(""), `"25GB"`, `"20GB"`, 1),
				ExpectError: regexp.MustCompile(`Disk can't shrink`),
			},
		},
	})
}

// On a VM Terraform created, changing a creation-time setting or the image
// still replaces it.
func TestVMCreatedChangesReplace(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, `{"vms":[]}`, `[]`)
	cfg := func(image, env string) string {
		return fmt.Sprintf(`
resource "exedev_vm" "app" {
  name  = "app"
  image = %q
  tags  = ["web"]
  env   = { APP_ENV = %q }
}`, image, env)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{
			{
				Config: cfg("ubuntu:22.04", "prod"),
				Check: resource.ComposeAggregateTestCheckFunc(
					wroteExactly(f, "new --json --name=app --image=ubuntu:22.04 --env 'APP_ENV=prod' --tag=web"),
					resource.TestCheckResourceAttr("exedev_vm.app", "disk", "20GB"),
				),
			},
			{
				Config: cfg("ubuntu:22.04", "staging"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("exedev_vm.app", plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
			{
				Config: cfg("ubuntu:24.04", "staging"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("exedev_vm.app", plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
	})
}

// The read-only import plan the acceptance test runs against the real
// devbox: it must pass, and must send nothing, on the recorded account.
func TestVMImportPlanOnlyAgainstFake(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	body := `name = "mcslim-dev01"
  image = "boldsoftware/exeuntu"
  disk  = "25GB"
  tags  = ["devbox"]
  env   = { A = "b" }`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{{
			Config:             vmImportPlanConfig("mcslim-dev01", body),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true, // env is recorded in state, an in-place update
		}},
	})
	if w := f.writes(); len(w) > 0 {
		t.Fatalf("plan-only import sent %q", w)
	}
}
