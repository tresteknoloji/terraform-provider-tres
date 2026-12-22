package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type volumeResource struct{ client *Client }

func NewVolumeResource() resource.Resource { return &volumeResource{} }

type volumeModel struct {
	ID           types.String  `tfsdk:"id"`
	Name         types.String  `tfsdk:"name"`
	SizeGb       types.Int64   `tfsdk:"size_gb"`
	Region       types.String  `tfsdk:"region"`
	ProjectID    types.Int64   `tfsdk:"project_id"`
	Status       types.String  `tfsdk:"status"`
	AttachedTo   types.String  `tfsdk:"attached_to"`
	Device       types.String  `tfsdk:"device"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	Currency     types.String  `tfsdk:"currency"`
}

type volumeAPI struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	SizeGb       int64   `json:"size_gb"`
	Status       string  `json:"status"`
	Region       string  `json:"region"`
	AttachedTo   string  `json:"attached_to"`
	Device       string  `json:"device"`
	MonthlyPrice float64 `json:"monthly_price"`
	Currency     string  `json:"currency"`
	ProjectID    *int64  `json:"project_id"`
}

type volumeEnvelope struct {
	Volume volumeAPI `json:"volume"`
}

func (r *volumeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume"
}

func (r *volumeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	// UseStateForUnknown FIRST: an unconfigured (generated) name must not force a new volume on a resize.
	repStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **block volume** — an independent disk that lives on its own, separate from any server, and keeps its data. `size_gb` grows **in place**; every other argument forces a new volume. Attach it to a server with `tres_volume_attachment` — this resource manages the volume's lifecycle.",
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Computed: true, MarkdownDescription: "Volume ID (uuid).", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":          schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Display name (generated if empty). There is no in-place rename — a change **forces a new volume**.", PlanModifiers: repStr},
			"size_gb":       schema.Int64Attribute{Required: true, MarkdownDescription: "Size in GB (10–16384). **Mutable** — an increase grows the volume in place; it cannot be shrunk."},
			"region":        schema.StringAttribute{Required: true, MarkdownDescription: "Region name/slug (GET `/locations`). Changing it **forces a new volume**.", PlanModifiers: []planmodifier.String{replaceUnlessImportedString{}}},
			"project_id":    schema.Int64Attribute{Optional: true, Computed: true, MarkdownDescription: projectIDDescription, PlanModifiers: projectIDModifiers()},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Current status (`creating`, `available`, `attached`, …)."},
			"attached_to":   schema.StringAttribute{Computed: true, MarkdownDescription: "Uuid of the server this volume is attached to (empty when free). Manage the attachment with `tres_volume_attachment`."},
			"device":        schema.StringAttribute{Computed: true, MarkdownDescription: "Guest device path while attached (e.g. `/dev/vdb`)."},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Estimated monthly price."},
			"currency":      schema.StringAttribute{Computed: true, MarkdownDescription: "Currency."},
		},
	}
}

func (r *volumeResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

// ModifyPlan — a volume only grows: reject a smaller size_gb at plan time.
func (r *volumeResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if known(plan.SizeGb) && known(state.SizeGb) && plan.SizeGb.ValueInt64() < state.SizeGb.ValueInt64() {
		resp.Diagnostics.AddAttributeError(path.Root("size_gb"), "Volume cannot be shrunk",
			fmt.Sprintf("The volume is %d GB; size_gb can only be increased (requested %d GB).", state.SizeGb.ValueInt64(), plan.SizeGb.ValueInt64()))
	}
}

func (r *volumeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := map[string]any{
		"size_gb": plan.SizeGb.ValueInt64(),
		"region":  plan.Region.ValueString(),
	}
	if !plan.Name.IsNull() && plan.Name.ValueString() != "" {
		body["name"] = plan.Name.ValueString()
	}
	if known(plan.ProjectID) {
		body["project_id"] = plan.ProjectID.ValueInt64()
	}

	var out volumeEnvelope
	if err := r.client.Post(ctx, "/volumes", body, &out); err != nil {
		resp.Diagnostics.AddError("Volume could not be created", err.Error())
		return
	}
	r.apply(&plan, out.Volume)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *volumeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var out volumeEnvelope
	if err := r.client.Get(ctx, "/volumes/"+state.ID.ValueString(), &out); err != nil {
		handleReadError(ctx, resp, err, "Volume")
		return
	}
	if out.Volume.Status == "terminated" {
		resp.State.RemoveResource(ctx)
		return
	}
	r.apply(&state, out.Volume)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *volumeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	if plan.SizeGb.ValueInt64() != state.SizeGb.ValueInt64() {
		if plan.SizeGb.ValueInt64() < state.SizeGb.ValueInt64() {
			resp.Diagnostics.AddError("Volume cannot be shrunk", "size_gb can only be increased.")
			return
		}
		if err := r.client.Post(ctx, "/volumes/"+id+"/actions/resize", map[string]any{"size_gb": plan.SizeGb.ValueInt64()}, nil); err != nil {
			resp.Diagnostics.AddError("Volume could not be resized", err.Error())
			return
		}
	}

	var out volumeEnvelope
	if err := r.client.Get(ctx, "/volumes/"+id, &out); err != nil {
		resp.Diagnostics.AddError("Volume could not be read after update", err.Error())
		return
	}
	r.apply(&plan, out.Volume)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(clearImported(ctx, resp.Private)...)
}

func (r *volumeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/volumes/"+state.ID.ValueString())); err != nil {
		resp.Diagnostics.AddError("Volume could not be deleted", err.Error())
	}
}

func (r *volumeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importStateWithAdoption(ctx, req, resp, path.Root("id"))
}

// apply maps the API volume onto the model. Region stays the user-provided value
// (name/slug input); everything else comes from the API.
func (r *volumeResource) apply(m *volumeModel, v volumeAPI) {
	m.ID = types.StringValue(v.ID)
	m.Name = types.StringValue(v.Name)
	m.SizeGb = types.Int64Value(v.SizeGb)
	m.Status = types.StringValue(v.Status)
	m.AttachedTo = types.StringValue(v.AttachedTo)
	m.Device = types.StringValue(v.Device)
	m.MonthlyPrice = types.Float64Value(v.MonthlyPrice)
	m.Currency = types.StringValue(v.Currency)
	setProjectID(&m.ProjectID, v.ProjectID)
}

var (
	_ resource.Resource                = &volumeResource{}
	_ resource.ResourceWithImportState = &volumeResource{}
	_ resource.ResourceWithModifyPlan  = &volumeResource{}
)
