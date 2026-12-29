package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/benjamin-lykins/terraform-provider-exedev/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                = &vmResource{}
	_ resource.ResourceWithImportState = &vmResource{}
	_ resource.ResourceWithModifyPlan  = &vmResource{}
)

// vmResourceModel maps the schema attributes for exedev_vm.
type vmResourceModel struct {
	// ID is the VM name (used as stable identifier in state).
	ID types.String `tfsdk:"id"`
	// Name is the VM name. Optional; exe.dev auto-generates one if omitted.
	Name types.String `tfsdk:"name"`
	// Image is the container image (e.g. "ubuntu:22.04").
	Image types.String `tfsdk:"image"`
	// CPU is the number of allocated CPUs.
	CPU types.Int64 `tfsdk:"cpu"`
	// Memory is the memory allocation (e.g. "8GB").
	Memory types.String `tfsdk:"memory"`
	// Disk is the disk size (e.g. "20GB"). It can grow but never shrink.
	Disk types.String `tfsdk:"disk"`
	// Tags are the VM's tags, which integrations can attach to.
	Tags types.Set `tfsdk:"tags"`
	// Command overrides the default container start command. Create-only.
	Command types.String `tfsdk:"command"`
	// Env is a map of KEY=VALUE environment variables. Create-only.
	Env types.Map `tfsdk:"env"`
	// Integrations are the integrations attached directly to the VM (vm:<name>).
	Integrations types.Set `tfsdk:"integrations"`
	// SetupScript is a script to run on first boot. Create-only.
	SetupScript types.String `tfsdk:"setup_script"`
	// Hostname is the computed public hostname (name.exe.xyz).
	Hostname types.String `tfsdk:"hostname"`
	// Status is the computed VM status (running, stopped, etc.).
	Status types.String `tfsdk:"status"`
	// Region is the computed region where the VM was placed.
	Region types.String `tfsdk:"region"`
}

// vmAPIResponse is used to decode the JSON returned by exe.dev commands.
// Fields match the actual JSON keys returned by the ls --json command.
type vmAPIResponse struct {
	// ls --json returns vm_name; new --json may return name
	VMName              string   `json:"vm_name"`
	Name                string   `json:"name"`
	HTTPSURL            string   `json:"https_url"`
	Image               string   `json:"image"`
	AllocatedCPUs       int64    `json:"allocated_cpus"`
	MemoryCapacityBytes int64    `json:"memory_capacity_bytes"`
	DiskCapacityBytes   int64    `json:"disk_capacity_bytes"`
	Tags                []string `json:"tags"`
	Status              string   `json:"status"`
	Region              string   `json:"region"`
	SSHDest             string   `json:"ssh_dest"`
}

// effectiveName returns the VM name from whichever field is populated.
func (v vmAPIResponse) effectiveName() string {
	if v.VMName != "" {
		return v.VMName
	}
	return v.Name
}

// effectiveHostname returns the public hostname from the API response.
func (v vmAPIResponse) effectiveHostname() string {
	if h, ok := strings.CutPrefix(v.HTTPSURL, "https://"); ok && h != "" {
		return h
	}
	if v.SSHDest != "" {
		return v.SSHDest
	}
	return v.effectiveName() + ".exe.xyz"
}

// vmListResponse is the envelope returned by ls --json.
type vmListResponse struct {
	VMs []vmAPIResponse `json:"vms"`
}

// vmResource is the concrete resource implementation.
type vmResource struct {
	client *client.Client
}

// NewVMResource returns a new vmResource factory function.
func NewVMResource() resource.Resource {
	return &vmResource{}
}

func (r *vmResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vm"
}

// createOnlyDescription explains how command, env and setup_script plan.
const createOnlyDescription = " exe.dev only takes it at creation and can't report it back, so: changing it forces a new VM; " +
	"setting it on a VM whose state has none (an imported VM) only records it in state; removing it only forgets it."

func (r *vmResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an [exe.dev](https://exe.dev) virtual machine.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The VM name, used as the stable identifier.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "VM name. Auto-generated by exe.dev if not specified. Renamed in place.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"image": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Container image (e.g. `ubuntu:22.04`). Read back from exe.dev. Changing it to a different image forces a new VM; " +
					"`docker.io/`, `library/` and `:latest` are ignored when comparing.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIf(imageChanged,
						"Changing to a different image forces a new VM.", "Changing to a different image forces a new VM."),
				},
			},
			"cpu": schema.Int64Attribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Number of CPUs. Read back from exe.dev. Resized in place.",
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"memory": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Memory (e.g. `8GB`; a bare number is GB, and GB means GiB). Read back from exe.dev. Resized in place.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"disk": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Disk size (e.g. `20GB`, `50G`; a bare number is GB, and GB means GiB). Read back from exe.dev. " +
					"Grown in place; a smaller size is a plan error, as exe.dev can't shrink a disk.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"tags": schema.SetAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				MarkdownDescription: "VM tags, without `#` (integrations attached to `tag:<name>` reach every VM with that tag). " +
					"Updated in place with `tag` and `tag -d`. When set, it is the whole list; when omitted, tags are read but not managed.",
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
			},
			"command": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Container start command: `auto`, `none`, or a custom command." + createOnlyDescription,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(createOnlyStringChanged, createOnlyReplaceDescription, createOnlyReplaceDescription),
				},
			},
			"env": schema.MapAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Environment variables as a map of KEY to VALUE." + createOnlyDescription,
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.RequiresReplaceIf(createOnlyMapChanged, createOnlyReplaceDescription, createOnlyReplaceDescription),
				},
			},
			"integrations": schema.SetAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Names of the integrations attached to this VM directly (`vm:<name>`), as `new --integration` does. " +
					"Attachments through a tag or `auto:all` aren't listed. Updated in place with `integrations attach`/`detach`. " +
					"When set, it is the whole list; when omitted, it is read but not managed. " +
					"Manage each `vm:` attachment either here or in the integration's `attach`, not both.",
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
			},
			"setup_script": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Setup script to run on first boot (max 10 KiB)." + createOnlyDescription,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(createOnlyStringChanged, createOnlyReplaceDescription, createOnlyReplaceDescription),
				},
			},
			"hostname": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The public hostname of the VM (e.g. `my-vm.exe.xyz`).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Current VM status.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"region": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Region where the VM is running.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

const createOnlyReplaceDescription = "Changing a creation-time setting forces a new VM."

// createOnlyStringChanged forces replacement only when both the state and the
// plan hold a value and they differ. A null state means exe.dev was never told
// the value through Terraform (an imported VM), so there's nothing to replace.
func createOnlyStringChanged(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = createOnlyChanged(req.StateValue.IsNull(), req.PlanValue.IsNull() || req.PlanValue.IsUnknown(),
		req.StateValue.Equal(req.PlanValue))
}

func createOnlyMapChanged(_ context.Context, req planmodifier.MapRequest, resp *mapplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = createOnlyChanged(req.StateValue.IsNull(), req.PlanValue.IsNull() || req.PlanValue.IsUnknown(),
		req.StateValue.Equal(req.PlanValue))
}

func createOnlyChanged(stateNull, planNullOrUnknown, equal bool) bool {
	return !stateNull && !planNullOrUnknown && !equal
}

// imageChanged forces replacement only for a different image, not a
// different spelling of the same one, and not when state has no image yet.
func imageChanged(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	if req.StateValue.IsNull() || req.StateValue.ValueString() == "" || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	resp.RequiresReplace = !sameImage(req.StateValue.ValueString(), req.PlanValue.ValueString())
}

// normalizeImage drops the parts of an image reference that don't change
// which image it names: a Docker Hub registry, the library/ namespace and a
// :latest tag.
func normalizeImage(ref string) string {
	ref = strings.TrimSpace(ref)
	for _, p := range []string{"docker.io/", "index.docker.io/", "registry-1.docker.io/"} {
		ref = strings.TrimPrefix(ref, p)
	}
	ref = strings.TrimPrefix(ref, "library/")
	if !strings.Contains(ref, "@") {
		ref = strings.TrimSuffix(ref, ":latest")
	}
	return ref
}

func sameImage(a, b string) bool {
	return normalizeImage(a) == normalizeImage(b)
}

// ModifyPlan handles what attribute plan modifiers can't see on their own.
func (r *vmResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state vmResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// id and hostname follow the name.
	if !plan.Name.IsUnknown() && !plan.Name.Equal(state.Name) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), types.StringUnknown())...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("hostname"), types.StringUnknown())...)
	}

	// exe.dev can't shrink a disk. Fail the plan rather than replace the VM.
	if pb, ok := parseSize(knownString(plan.Disk)); ok {
		if sb, ok := parseSize(knownString(state.Disk)); ok && pb < sb {
			resp.Diagnostics.AddAttributeError(path.Root("disk"), "Disk can't shrink",
				fmt.Sprintf("disk is %s and can only grow, so %s isn't possible. To rebuild the VM with a smaller disk, use -replace.",
					state.Disk.ValueString(), plan.Disk.ValueString()))
		}
	}

	// A resize can restart the VM, so its status isn't known until after.
	if needsResize(state, plan) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), types.StringUnknown())...)
	}

	// Creation-time settings set on an existing VM only go into state.
	for _, a := range []struct {
		name        string
		state, plan bool
	}{
		{"command", state.Command.IsNull(), plan.Command.IsNull() || plan.Command.IsUnknown()},
		{"env", state.Env.IsNull(), plan.Env.IsNull() || plan.Env.IsUnknown()},
		{"setup_script", state.SetupScript.IsNull(), plan.SetupScript.IsNull() || plan.SetupScript.IsUnknown()},
	} {
		if a.state && !a.plan {
			resp.Diagnostics.AddAttributeWarning(path.Root(a.name), a.name+" is only recorded in state",
				fmt.Sprintf("The VM already exists and exe.dev can't report or change its %s, so this plan records the configured value in state without sending it.", a.name))
		}
	}
}

func (r *vmResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected provider data type",
			fmt.Sprintf("Expected *client.Client, got %T", req.ProviderData),
		)
		return
	}
	r.client = c
}

func (r *vmResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vmResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	cmd, err := buildNewCommand(ctx, plan)
	if err != nil {
		resp.Diagnostics.AddError("Building new command", err.Error())
		return
	}

	tflog.Debug(ctx, "Executing exe.dev new command", map[string]any{"cmd": cmd})

	body, err := r.client.Exec(cmd)
	if err != nil {
		resp.Diagnostics.AddError("Creating VM", err.Error())
		return
	}

	vms, err := parseVMList(trimBOM(body))
	if err != nil || len(vms) == 0 {
		resp.Diagnostics.AddError("Parsing VM create response", fmt.Sprintf("could not parse response\nBody: %s", body))
		return
	}
	vm := vms[0]

	if vm.effectiveName() == "" {
		resp.Diagnostics.AddError("Parsing VM create response", "VM name not found in response: "+string(body))
		return
	}

	// The `new` response omits status, region, sizes and tags, so read the VM back.
	full, found, readErr := r.readVM(ctx, vm.effectiveName())
	if readErr == nil && found {
		vm = full
	}
	names, ok, err := r.attachedIntegrations(ctx, vm.effectiveName())
	if err != nil {
		resp.Diagnostics.AddError("Reading VM integrations", err.Error())
		return
	}
	if !ok {
		names = setStrings(ctx, plan.Integrations)
	}
	applyVMResponse(ctx, &plan, vm, names)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vmResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vmResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	vmName := state.ID.ValueString()
	vm, found, err := r.readVM(ctx, vmName)
	if err != nil {
		resp.Diagnostics.AddError("Reading VM", err.Error())
		return
	}
	if !found {
		// VM was deleted outside Terraform
		resp.State.RemoveResource(ctx)
		return
	}

	names, ok, err := r.attachedIntegrations(ctx, vmName)
	if err != nil {
		resp.Diagnostics.AddError("Reading VM integrations", err.Error())
		return
	}
	if !ok {
		names = setStrings(ctx, state.Integrations)
	}
	applyVMResponse(ctx, &state, vm, names)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *vmResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state vmResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.ID.ValueString()
	for _, cmd := range buildVMUpdateCommands(ctx, state, plan) {
		tflog.Debug(ctx, "Updating VM", map[string]any{"cmd": cmd})
		if _, err := r.client.Exec(cmd); err != nil {
			resp.Diagnostics.AddError("Updating VM", fmt.Sprintf("%s: %s", cmd, err))
			return
		}
	}
	if n := knownString(plan.Name); n != "" {
		name = n
	}

	vm, found, err := r.readVM(ctx, name)
	if err != nil {
		resp.Diagnostics.AddError("Reading VM after update", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	names, ok, err := r.attachedIntegrations(ctx, name)
	if err != nil {
		resp.Diagnostics.AddError("Reading VM integrations", err.Error())
		return
	}
	if !ok {
		names = setStrings(ctx, plan.Integrations)
	}
	applyVMResponse(ctx, &plan, vm, names)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// buildVMUpdateCommands returns the commands that take a VM from state to
// plan, in order: rename, resize, tags, then integration attachments.
// Creation-time settings (command, env, setup_script) send nothing.
func buildVMUpdateCommands(ctx context.Context, state, plan vmResourceModel) []string {
	var cmds []string
	name := state.ID.ValueString()

	if newName := knownString(plan.Name); newName != "" && newName != name {
		cmds = append(cmds, fmt.Sprintf("rename %s %s", client.ShellQuote(name), client.ShellQuote(newName)))
		name = newName
	}
	q := client.ShellQuote(name)

	var resize []string
	if !plan.CPU.IsUnknown() && !plan.CPU.IsNull() && !plan.CPU.Equal(state.CPU) {
		resize = append(resize, fmt.Sprintf("--cpu=%d", plan.CPU.ValueInt64()))
	}
	if sizeChanged(state.Memory, plan.Memory) {
		resize = append(resize, "--memory="+client.ShellQuote(plan.Memory.ValueString()))
	}
	if sizeChanged(state.Disk, plan.Disk) {
		resize = append(resize, "--disk="+client.ShellQuote(plan.Disk.ValueString()))
	}
	if len(resize) > 0 {
		cmds = append(cmds, "resize "+q+" "+strings.Join(resize, " "))
	}

	if !plan.Tags.IsUnknown() && !plan.Tags.IsNull() {
		add, remove := diffAttachments(ctx, state.Tags, plan.Tags)
		if len(remove) > 0 {
			cmds = append(cmds, "tag -d "+q+" "+quoteAll(remove))
		}
		if len(add) > 0 {
			cmds = append(cmds, "tag "+q+" "+quoteAll(add))
		}
	}

	if !plan.Integrations.IsUnknown() && !plan.Integrations.IsNull() {
		attach, detach := diffAttachments(ctx, state.Integrations, plan.Integrations)
		spec := client.ShellQuote("vm:" + name)
		for _, in := range detach {
			cmds = append(cmds, fmt.Sprintf("integrations detach %s %s", client.ShellQuote(in), spec))
		}
		for _, in := range attach {
			cmds = append(cmds, fmt.Sprintf("integrations attach %s %s", client.ShellQuote(in), spec))
		}
	}
	return cmds
}

// needsResize reports whether the plan changes CPU, memory or disk size.
func needsResize(state, plan vmResourceModel) bool {
	cpu := !plan.CPU.IsUnknown() && !plan.CPU.IsNull() && !plan.CPU.Equal(state.CPU)
	return cpu || sizeChanged(state.Memory, plan.Memory) || sizeChanged(state.Disk, plan.Disk)
}

// sizeChanged reports whether a known planned size differs in bytes from state.
// A different spelling of the same size ("20G" for "20GB") isn't a change.
func sizeChanged(state, plan types.String) bool {
	p := knownString(plan)
	if p == "" {
		return false
	}
	pb, ok := parseSize(p)
	if !ok {
		return p != knownString(state)
	}
	sb, ok := parseSize(knownString(state))
	return !ok || pb != sb
}

func quoteAll(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = client.ShellQuote(s)
	}
	return strings.Join(q, " ")
}

func (r *vmResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vmResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	vmName := state.ID.ValueString()
	cmd := fmt.Sprintf("rm %s", client.ShellQuote(vmName))
	tflog.Debug(ctx, "Deleting VM", map[string]any{"cmd": cmd})

	if _, err := r.client.Exec(cmd); err != nil {
		var execErr *client.ExecError
		// Treat 422 (command failed / already gone) as success for idempotency.
		if errors.As(err, &execErr) && execErr.StatusCode == 422 {
			return
		}
		resp.Diagnostics.AddError("Deleting VM", err.Error())
	}
}

func (r *vmResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// readVM fetches a single VM by name using `ls --json`.
// It returns (vm, true, nil) if found, (zero, false, nil) if not found,
// or (zero, false, err) on API error.
func (r *vmResource) readVM(ctx context.Context, name string) (vmAPIResponse, bool, error) {
	cmd := "ls --json"
	tflog.Debug(ctx, "Reading VM", map[string]any{"cmd": cmd})

	body, err := r.client.Exec(cmd)
	if err != nil {
		var execErr *client.ExecError
		if errors.As(err, &execErr) && (execErr.StatusCode == 404 || execErr.StatusCode == 422) {
			return vmAPIResponse{}, false, nil
		}
		return vmAPIResponse{}, false, err
	}

	vms, err := parseVMList(trimBOM(body))
	if err != nil {
		return vmAPIResponse{}, false, fmt.Errorf("parsing ls response: %w", err)
	}

	for _, vm := range vms {
		if vm.effectiveName() == name {
			return vm, true, nil
		}
	}
	return vmAPIResponse{}, false, nil
}

// attachedIntegrations lists the integrations attached to the VM as
// vm:<name>. It reports ok=false, with no error, when the token may not run
// `integrations list`, so that a token without it can still manage VMs.
func (r *vmResource) attachedIntegrations(ctx context.Context, vmName string) ([]string, bool, error) {
	list, err := listIntegrations(ctx, r.client)
	if err != nil {
		var execErr *client.ExecError
		if errors.As(err, &execErr) && (execErr.StatusCode == 401 || execErr.StatusCode == 403) {
			tflog.Warn(ctx, "Can't list integrations; keeping the VM's integrations from state", map[string]any{"error": err.Error()})
			return nil, false, nil
		}
		return nil, false, err
	}
	return vmIntegrationNames(list, vmName), true, nil
}

// vmIntegrationNames returns, sorted, the integrations attached to vm:<vmName>.
func vmIntegrationNames(list []integrationAPIResponse, vmName string) []string {
	spec := "vm:" + vmName
	names := []string{}
	for _, in := range list {
		if in.IsTeam {
			continue
		}
		for _, a := range in.Attachments {
			if a == spec {
				names = append(names, in.Name)
				break
			}
		}
	}
	sort.Strings(names)
	return names
}

// parseVMList parses the various shapes the ls --json response may take.
func parseVMList(body []byte) ([]vmAPIResponse, error) {
	// Primary shape: {"vms": [...]}
	var envelope vmListResponse
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.VMs != nil {
		return envelope.VMs, nil
	}
	// Fallback: flat array
	var list []vmAPIResponse
	if err := json.Unmarshal(body, &list); err == nil {
		return list, nil
	}
	// Fallback: single object
	var single vmAPIResponse
	if err := json.Unmarshal(body, &single); err == nil && single.effectiveName() != "" {
		return []vmAPIResponse{single}, nil
	}
	return nil, fmt.Errorf("unrecognised response shape: %s", body)
}

// buildNewCommand constructs the `new` CLI command string from the plan.
func buildNewCommand(ctx context.Context, plan vmResourceModel) (string, error) {
	var sb strings.Builder
	sb.WriteString("new --json")

	if s := knownString(plan.Name); s != "" {
		sb.WriteString(" --name=" + client.ShellQuote(s))
	}
	if s := knownString(plan.Image); s != "" {
		sb.WriteString(" --image=" + client.ShellQuote(s))
	}
	if !plan.CPU.IsNull() && !plan.CPU.IsUnknown() {
		sb.WriteString(fmt.Sprintf(" --cpu=%d", plan.CPU.ValueInt64()))
	}
	if s := knownString(plan.Memory); s != "" {
		sb.WriteString(" --memory=" + client.ShellQuote(s))
	}
	if s := knownString(plan.Disk); s != "" {
		sb.WriteString(" --disk=" + client.ShellQuote(s))
	}
	if s := knownString(plan.Command); s != "" {
		sb.WriteString(" --command=" + client.ShellQuote(s))
	}
	if s := knownString(plan.SetupScript); s != "" {
		// Escape newlines as \n per the API docs.
		sb.WriteString(" --setup-script=" + client.ShellQuote(strings.ReplaceAll(s, "\n", `\n`)))
	}

	if !plan.Env.IsNull() && !plan.Env.IsUnknown() {
		env := make(map[string]string, len(plan.Env.Elements()))
		if diags := plan.Env.ElementsAs(ctx, &env, false); diags.HasError() {
			return "", fmt.Errorf("reading env: %v", diags)
		}
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sb.WriteString(" --env " + client.ShellQuote(k+"="+env[k]))
		}
	}

	for _, t := range setStrings(ctx, plan.Tags) {
		sb.WriteString(" --tag=" + client.ShellQuote(t))
	}
	for _, i := range setStrings(ctx, plan.Integrations) {
		sb.WriteString(" --integration=" + client.ShellQuote(i))
	}

	return sb.String(), nil
}

// applyVMResponse copies what exe.dev reports about a VM into the model.
// integrations are the names attached as vm:<name>. A value in the model that
// means the same as the API's (another spelling of a size or an image) is
// kept, so that a refresh doesn't rewrite what the config says. Command, env
// and setup_script aren't reported, so they're left as they are.
func applyVMResponse(ctx context.Context, m *vmResourceModel, vm vmAPIResponse, integrations []string) {
	name := vm.effectiveName()
	m.ID = types.StringValue(name)
	m.Name = types.StringValue(name)
	m.Hostname = types.StringValue(vm.effectiveHostname())
	m.Status = types.StringValue(vm.Status)
	m.Region = types.StringValue(vm.Region)

	if vm.Image != "" {
		if !(knownString(m.Image) != "" && sameImage(m.Image.ValueString(), vm.Image)) {
			m.Image = types.StringValue(vm.Image)
		}
	} else if m.Image.IsUnknown() {
		m.Image = types.StringNull()
	}

	if vm.AllocatedCPUs > 0 {
		m.CPU = types.Int64Value(vm.AllocatedCPUs)
	} else if m.CPU.IsUnknown() {
		m.CPU = types.Int64Null()
	}
	m.Memory = sizeValue(m.Memory, vm.MemoryCapacityBytes)
	m.Disk = sizeValue(m.Disk, vm.DiskCapacityBytes)

	tags := vm.Tags
	if tags == nil {
		tags = []string{}
	}
	m.Tags, _ = types.SetValueFrom(ctx, types.StringType, tags)

	if integrations == nil {
		integrations = []string{}
	}
	m.Integrations, _ = types.SetValueFrom(ctx, types.StringType, integrations)
}

// trimBOM removes any UTF-8 BOM from the start of b.
func trimBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}
