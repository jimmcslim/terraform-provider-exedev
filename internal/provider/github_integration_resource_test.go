package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

const ghAddr = "exedev_github_integration.ha"

func ghConfig(withImport bool, body string) string {
	imp := ""
	if withImport {
		imp = `
import {
  to = exedev_github_integration.ha
  id = "agilewallaby-ha"
}`
	}
	return fmt.Sprintf(`%s
resource "exedev_github_integration" "ha" {
  name       = "agilewallaby-ha"
%s
}`, imp, body)
}

const ghLive = `
  repository = "AgileWallaby/ha"
  attach     = ["tag:agilewallaby-ha"]`

// Importing the live integration with a matching config plans no change.
func TestGitHubIntegrationImportPlansNoChange(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{{
			Config: ghConfig(true, ghLive),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ghAddr, plancheck.ResourceActionNoop)},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				noWrites(f),
				resource.TestCheckResourceAttr(ghAddr, "readonly", "false"),
				resource.TestCheckResourceAttr(ghAddr, "act_as_user", "false"),
				resource.TestCheckResourceAttr(ghAddr, "team", "false"),
			),
		}},
	})
}

// readonly, act_as_user, comment and a repository of the same owner edit in
// place; another owner replaces; out-of-band attachments show in the plan.
func TestGitHubIntegrationUpdates(t *testing.T) {
	requireTerraform(t)
	f, c := newFakeExeDev(t, dev01LsFixture, dev01IntegrationsFixture)

	edited := `
  repository  = "AgileWallaby/homelab"
  attach      = ["tag:agilewallaby-ha", "vm:mcslim-dev01"]
  readonly    = true
  act_as_user = true
  comment     = "it's managed"`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{
			{Config: ghConfig(true, ghLive)},
			{
				PreConfig: f.resetCommands,
				Config:    ghConfig(false, edited),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ghAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					wroteExactly(f,
						`integrations edit agilewallaby-ha --repository=AgileWallaby/homelab --readonly=true --act-as-user=true --comment='it'\''s managed'`,
						"integrations attach agilewallaby-ha vm:mcslim-dev01",
					),
					resource.TestCheckResourceAttr(ghAddr, "readonly", "true"),
					resource.TestCheckResourceAttr(ghAddr, "act_as_user", "true"),
				),
			},
			{Config: ghConfig(false, edited), PlanOnly: true},
			// Turning the flags off sends =false.
			{
				PreConfig: f.resetCommands,
				Config:    ghConfig(false, ghLive),
				Check: wroteExactly(f,
					"integrations edit agilewallaby-ha --repository=AgileWallaby/ha --readonly=false --act-as-user=false --comment=''",
					"integrations detach agilewallaby-ha vm:mcslim-dev01",
				),
			},
			// Another attachment, made outside Terraform, plans a detach.
			{
				PreConfig: func() {
					f.mutate(func(f *fakeExeDev) {
						gh := f.findIntegration("agilewallaby-ha", false)
						gh["attachments"] = append(attachments(gh), "auto:all")
					})
				},
				Config:             ghConfig(false, ghLive),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: ghConfig(false, ghLive)},
			// A repository of another owner replaces the integration.
			{
				Config: ghConfig(false, `
  repository = "jimmcslim/ha"
  attach     = ["tag:agilewallaby-ha"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ghAddr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
	})
}

func TestGitHubIntegrationValidation(t *testing.T) {
	requireTerraform(t)
	_, c := newFakeExeDev(t, dev01LsFixture, `[]`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories(c),
		Steps: []resource.TestStep{
			{
				Config:      ghConfig(false, `repository = "AgileWallaby/ha"`+"\n  team = true\n  act_as_user = true"),
				ExpectError: regexp.MustCompile(`act_as_user is not available on team integrations`),
			},
			{
				Config:      ghConfig(false, `repository = "ha"`),
				ExpectError: regexp.MustCompile(`repository must be owner/repo`),
			},
		},
	})
}

func TestBuildGitHubIntegrationAddCommand(t *testing.T) {
	plan := githubIntegrationResourceModel{
		Name:       types.StringValue("blog"),
		Repository: types.StringValue("ghuser/blog"),
		Attach:     strSet(t, "vm:my-vm", "tag:prod"),
		ReadOnly:   types.BoolValue(true),
		ActAsUser:  types.BoolValue(false),
		Comment:    types.StringNull(),
		Team:       types.BoolValue(false),
	}
	got := buildGitHubIntegrationAddCommand(context.Background(), plan)
	want := "integrations add github --name=blog --repository=ghuser/blog --attach=tag:prod --attach=vm:my-vm --readonly"
	if got != want {
		t.Errorf("add command\n got: %s\nwant: %s", got, want)
	}
}

func TestBuildGitHubIntegrationEditCommandNothingChanged(t *testing.T) {
	m := githubIntegrationResourceModel{
		Repository: types.StringValue("ghuser/blog"), ReadOnly: types.BoolValue(false),
		ActAsUser: types.BoolValue(false), Comment: types.StringNull(), Team: types.BoolValue(false),
	}
	if cmd, ok := buildGitHubIntegrationEditCommand("blog", m, m); ok {
		t.Errorf("expected no edit, got %q", cmd)
	}
}

func TestApplyGitHubIntegrationResponseKeepsRepositoryCase(t *testing.T) {
	ctx := context.Background()
	list, err := parseIntegrationList([]byte(dev01IntegrationsFixture))
	if err != nil {
		t.Fatal(err)
	}
	in, ok := findIntegration(list, "agilewallaby-ha", false)
	if !ok {
		t.Fatal("agilewallaby-ha not found")
	}
	m := githubIntegrationResourceModel{Repository: types.StringValue("agilewallaby/HA"), Comment: types.StringNull()}
	applyGitHubIntegrationResponse(ctx, &m, in)
	if got := m.Repository.ValueString(); got != "agilewallaby/HA" {
		t.Errorf("repository = %q, want the config's spelling kept", got)
	}
	m = githubIntegrationResourceModel{Repository: types.StringNull(), Comment: types.StringNull()}
	applyGitHubIntegrationResponse(ctx, &m, in)
	if got := m.Repository.ValueString(); got != "AgileWallaby/ha" {
		t.Errorf("repository after import = %q", got)
	}
	if m.ReadOnly.ValueBool() || m.ActAsUser.ValueBool() {
		t.Errorf("flags absent in JSON should read false: %+v", m)
	}
	in.ReadOnly, in.Config.ActAsUser = true, true
	applyGitHubIntegrationResponse(ctx, &m, in)
	if !m.ReadOnly.ValueBool() || !m.ActAsUser.ValueBool() {
		t.Errorf("flags not read: %+v", m)
	}
}
