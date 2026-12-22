package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type networkResource struct{ client *Client }

func NewNetworkResource() resource.Resource { return &networkResource{} }

type networkModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	CIDR      types.String `tfsdk:"cidr"`
	ProjectID types.Int64  `tfsdk:"project_id"`
	Status    types.String `tfsdk:"status"`
}

type networkAPI struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CIDR      string `json:"cidr"`
	Status    string `json:"status"`
	ProjectID *int64 `json:"project_id"`
}

type networkEnvelope struct {
	Network networkAPI `json:"network"`
}

func (r *networkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_network"
}

func (r *networkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Private network (VPC / VXLAN) — an isolated RFC1918 range. Every argument forces a new network.",
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{Computed: true, MarkdownDescription: "Network ID (uuid).", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name": schema.StringAttribute{Required: true, MarkdownDescription: "Network name.", PlanModifiers: repStr},
			"cidr": schema.StringAttribute{Required: true, MarkdownDescription: "RFC1918 range (e.g. `10.20.0.0/16`).", PlanModifiers: repStr},
			"project_id": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: projectIDDescription,
				PlanModifiers:       projectIDModifiers(),
			},
			"status": schema.StringAttribute{Computed: true, MarkdownDescription: "Network status."},
		},
	}
}

func (r *networkResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *networkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan networkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"name": plan.Name.ValueString(), "cidr": plan.CIDR.ValueString()}
	if known(plan.ProjectID) {
		body["project_id"] = plan.ProjectID.ValueInt64()
	}
	var out networkEnvelope
	if err := r.client.Post(ctx, "/networks", body, &out); err != nil {
		resp.Diagnostics.AddError("Network could not be created", err.Error())
		return
	}
	r.apply(&plan, out.Network)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *networkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state networkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out networkEnvelope
	if err := r.client.Get(ctx, "/networks/"+state.ID.ValueString(), &out); err != nil {
		handleReadError(ctx, resp, err, "Network")
		return
	}
	r.apply(&state, out.Network)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update — every argument forces a new network; the only in-place change is adopting a configured
// project_id into a state that had none (state written by an older provider version).
func (r *networkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan networkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out networkEnvelope
	if err := r.client.Get(ctx, "/networks/"+plan.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Network could not be read", err.Error())
		return
	}
	r.apply(&plan, out.Network)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *networkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state networkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/networks/"+state.ID.ValueString())); err != nil {
		resp.Diagnostics.AddError("Network could not be deleted", err.Error())
	}
}

func (r *networkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *networkResource) apply(m *networkModel, api networkAPI) {
	m.ID = types.StringValue(api.ID)
	m.Name = types.StringValue(api.Name)
	m.CIDR = types.StringValue(api.CIDR)
	m.Status = types.StringValue(api.Status)
	setProjectID(&m.ProjectID, api.ProjectID)
}

var (
	_ resource.Resource                = &networkResource{}
	_ resource.ResourceWithImportState = &networkResource{}
)
