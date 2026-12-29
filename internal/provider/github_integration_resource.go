package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/benjamin-lykins/terraform-provider-exedev/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                   = &githubIntegrationResource{}
	_ resource.ResourceWithImportState    = &githubIntegrationResource{}
	_ resource.ResourceWithModifyPlan     = &githubIntegrationResource{}
	_ resource.ResourceWithValidateConfig = &githubIntegrationResource{}
)

// integrationKindGitHub is the exe.dev integration type for GitHub repositories.
const integrationKindGitHub = "github"

type githubIntegrationResourceModel struct {
	ID         types.String `tfsdk:"id"`
	Name       types.String `tfsdk:"name"`
	Repository types.String `tfsdk:"repository"`
	Attach     types.Set    `tfsdk:"attach"`
	ReadOnly   types.Bool   `tfsdk:"readonly"`
	ActAsUser  types.Bool   `tfsdk:"act_as_user"`
	Comment    types.String `tfsdk:"comment"`
	Team       types.Bool   `tfsdk:"team"`
}

type githubIntegrationResource struct {
	client *client.Client
}

// NewGitHubIntegrationResource returns a new githubIntegrationResource factory function.
func NewGitHubIntegrationResource() resource.Resource {
	return &githubIntegrationResource{}
}

func (r *githubIntegrationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_github_integration"
}

func (r *githubIntegrationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an [exe.dev](https://exe.dev) GitHub integration for one repository. " +
			"Attached VMs reach the repository through `https://github.int.exe.xyz/<owner>/<repo>.git` without a token on the VM.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The integration name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Integration name. Renamed in place.",
			},
			"repository": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "GitHub repository as `owner/repo`. Another repository of the same owner is set in place " +
					"with `integrations edit --repository`; a different owner forces a new integration, since it can need a different GitHub App installation.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(repositoryOwnerChanged,
						"A repository with a different owner forces a new integration.",
						"A repository with a different owner forces a new integration."),
				},
			},
			"attach": schema.SetAttribute{
				Optional:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Where the integration is mounted: `vm:<name>`, `tag:<name>` or `auto:all`. Team integrations only accept `tag:<name>`. " +
					"The set is the whole list: an attachment made outside Terraform shows in the plan as one to detach. Updated in place with `integrations attach`/`detach`.",
			},
			"readonly": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Allow reads but not writes, for both the API and git. Updated in place.",
			},
			"act_as_user": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Authenticate as your GitHub user instead of the exe.dev GitHub App, for pushes, reviews and merges too. Not available on team integrations. Updated in place.",
			},
			"comment": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Free-form comment stored with the integration. Updated in place.",
			},
			"team": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Create a team integration instead of a personal one. Changing this forces a new integration.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.RequiresReplace(),
				},
			},
		},
	}
}

// repositoryOwnerChanged forces replacement only when the owner part of
// owner/repo changes. Owners are compared case-insensitively, as GitHub does.
func repositoryOwnerChanged(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	if req.StateValue.IsNull() || req.PlanValue.IsUnknown() || req.PlanValue.IsNull() {
		return
	}
	resp.RequiresReplace = !strings.EqualFold(repositoryOwner(req.StateValue.ValueString()), repositoryOwner(req.PlanValue.ValueString()))
}

func repositoryOwner(repo string) string {
	owner, _, _ := strings.Cut(repo, "/")
	return owner
}

func (r *githubIntegrationResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg githubIntegrationResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.ActAsUser.ValueBool() && cfg.Team.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("act_as_user"), "act_as_user is not available on team integrations",
			"exe.dev only lets a personal GitHub integration act as your GitHub user.")
	}
	if repo := cfg.Repository; !repo.IsNull() && !repo.IsUnknown() {
		owner, name, ok := strings.Cut(repo.ValueString(), "/")
		if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			resp.Diagnostics.AddAttributeError(path.Root("repository"), "Invalid repository",
				fmt.Sprintf("repository must be owner/repo, got %q", repo.ValueString()))
		}
	}
}

// ModifyPlan marks id unknown when the name changes, since id is the name.
func (r *githubIntegrationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var planName, stateName types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("name"), &planName)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &stateName)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !planName.Equal(stateName) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), types.StringUnknown())...)
	}
}

func (r *githubIntegrationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data type", fmt.Sprintf("Expected *client.Client, got %T", req.ProviderData))
		return
	}
	r.client = c
}

func (r *githubIntegrationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan githubIntegrationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	cmd := buildGitHubIntegrationAddCommand(ctx, plan)
	tflog.Debug(ctx, "Adding GitHub integration", map[string]any{"cmd": cmd})
	if _, err := r.client.Exec(cmd); err != nil {
		resp.Diagnostics.AddError("Adding GitHub integration", err.Error())
		return
	}

	name := plan.Name.ValueString()
	in, found, err := readIntegration(ctx, r.client, name, plan.Team.ValueBool())
	if err != nil {
		resp.Diagnostics.AddError("Reading GitHub integration after add", err.Error())
		return
	}
	if !found {
		resp.Diagnostics.AddError("Reading GitHub integration after add", fmt.Sprintf("integration %q not found after add", name))
		return
	}
	applyGitHubIntegrationResponse(ctx, &plan, in)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *githubIntegrationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state githubIntegrationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	in, found, err := readIntegration(ctx, r.client, state.ID.ValueString(), state.Team.ValueBool())
	if err != nil {
		resp.Diagnostics.AddError("Reading GitHub integration", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	if in.Type != integrationKindGitHub {
		resp.Diagnostics.AddError("Unsupported integration type",
			fmt.Sprintf("integration %q has type %q; exedev_github_integration only manages %q integrations", in.Name, in.Type, integrationKindGitHub))
		return
	}

	applyGitHubIntegrationResponse(ctx, &state, in)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *githubIntegrationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state githubIntegrationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	team := plan.Team.ValueBool()
	name := state.ID.ValueString()

	if newName := plan.Name.ValueString(); newName != name {
		cmd := fmt.Sprintf("integrations rename %s %s%s", client.ShellQuote(name), client.ShellQuote(newName), teamFlag(team))
		tflog.Debug(ctx, "Renaming GitHub integration", map[string]any{"cmd": cmd})
		if _, err := r.client.Exec(cmd); err != nil {
			resp.Diagnostics.AddError("Renaming GitHub integration", err.Error())
			return
		}
		name = newName
	}

	if cmd, ok := buildGitHubIntegrationEditCommand(name, state, plan); ok {
		tflog.Debug(ctx, "Editing GitHub integration", map[string]any{"cmd": cmd})
		if _, err := r.client.Exec(cmd); err != nil {
			resp.Diagnostics.AddError("Editing GitHub integration", err.Error())
			return
		}
	}

	if err := syncAttachments(ctx, r.client, name, team, state.Attach, plan.Attach); err != nil {
		resp.Diagnostics.AddError("Changing GitHub integration attachments", err.Error())
		return
	}

	in, found, err := readIntegration(ctx, r.client, name, team)
	if err != nil {
		resp.Diagnostics.AddError("Reading GitHub integration after update", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	applyGitHubIntegrationResponse(ctx, &plan, in)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *githubIntegrationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state githubIntegrationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name, team := state.ID.ValueString(), state.Team.ValueBool()
	cmd := fmt.Sprintf("integrations remove %s%s", client.ShellQuote(name), teamFlag(team))
	tflog.Debug(ctx, "Removing GitHub integration", map[string]any{"cmd": cmd})
	if _, err := r.client.Exec(cmd); err != nil {
		var execErr *client.ExecError
		if errors.As(err, &execErr) && (execErr.StatusCode == 404 || execErr.StatusCode == 422) {
			if _, found, readErr := readIntegration(ctx, r.client, name, team); readErr == nil && !found {
				return
			}
		}
		resp.Diagnostics.AddError("Removing GitHub integration", err.Error())
	}
}

// ImportState imports by name. Prefix the name with `team/` to import a team integration.
func (r *githubIntegrationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	name, team := parseIntegrationImportID(req.ID)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("team"), team)...)
}

// buildGitHubIntegrationAddCommand constructs `integrations add github …` from the plan.
func buildGitHubIntegrationAddCommand(ctx context.Context, plan githubIntegrationResourceModel) string {
	var sb strings.Builder
	sb.WriteString("integrations add " + integrationKindGitHub)
	sb.WriteString(" --name=" + client.ShellQuote(plan.Name.ValueString()))
	sb.WriteString(" --repository=" + client.ShellQuote(plan.Repository.ValueString()))
	for _, spec := range setStrings(ctx, plan.Attach) {
		sb.WriteString(" --attach=" + client.ShellQuote(spec))
	}
	if plan.ReadOnly.ValueBool() {
		sb.WriteString(" --readonly")
	}
	if plan.ActAsUser.ValueBool() {
		sb.WriteString(" --act-as-user")
	}
	if s := knownString(plan.Comment); s != "" {
		sb.WriteString(" --comment=" + client.ShellQuote(s))
	}
	sb.WriteString(teamFlag(plan.Team.ValueBool()))
	return sb.String()
}

// buildGitHubIntegrationEditCommand constructs `integrations edit …` with only
// the fields that change; edit keeps any field it isn't given. It reports
// false when there is nothing to edit.
func buildGitHubIntegrationEditCommand(name string, state, plan githubIntegrationResourceModel) (string, bool) {
	var flags []string
	if plan.Repository.ValueString() != state.Repository.ValueString() {
		flags = append(flags, "--repository="+client.ShellQuote(plan.Repository.ValueString()))
	}
	if !plan.ReadOnly.Equal(state.ReadOnly) {
		flags = append(flags, fmt.Sprintf("--readonly=%t", plan.ReadOnly.ValueBool()))
	}
	if !plan.ActAsUser.Equal(state.ActAsUser) {
		flags = append(flags, fmt.Sprintf("--act-as-user=%t", plan.ActAsUser.ValueBool()))
	}
	if knownString(plan.Comment) != knownString(state.Comment) {
		flags = append(flags, "--comment="+client.ShellQuote(knownString(plan.Comment)))
	}
	if len(flags) == 0 {
		return "", false
	}
	return "integrations edit " + client.ShellQuote(name) + " " + strings.Join(flags, " ") + teamFlag(plan.Team.ValueBool()), true
}

// applyGitHubIntegrationResponse copies the API's view of a GitHub integration into the model.
func applyGitHubIntegrationResponse(ctx context.Context, m *githubIntegrationResourceModel, in integrationAPIResponse) {
	m.ID = types.StringValue(in.Name)
	m.Name = types.StringValue(in.Name)
	m.Team = types.BoolValue(in.IsTeam)
	m.ReadOnly = types.BoolValue(in.ReadOnly || in.Config.ReadOnly)
	m.ActAsUser = types.BoolValue(in.ActAsUser || in.Config.ActAsUser)

	repos := in.Config.Repositories
	if len(repos) == 0 {
		repos = in.Repositories
	}
	// GitHub names are case-insensitive: keep the config's spelling if it
	// names the same repository.
	if len(repos) > 0 && !strings.EqualFold(m.Repository.ValueString(), repos[0]) {
		m.Repository = types.StringValue(repos[0])
	}

	m.Attach = attachmentsValue(ctx, m.Attach, in.Attachments)

	if in.Comment != "" {
		m.Comment = types.StringValue(in.Comment)
	} else if !m.Comment.IsNull() {
		m.Comment = types.StringNull()
	}
}
