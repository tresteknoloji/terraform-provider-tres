package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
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
	Servers   types.List   `tfsdk:"servers"`
}

type networkAPI struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	CIDR      string             `json:"cidr"`
	Status    string             `json:"status"`
	ProjectID *int64             `json:"project_id"`
	Servers   []networkServerAPI `json:"servers"` // servers attached to the network
}

// networkServerAPI — a server attached to the network (network object).
type networkServerAPI struct {
	ServerID string `json:"server_id"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Status   string `json:"status"`
}

var networkServerObjType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"server_id": types.StringType, "name": types.StringType, "ip": types.StringType, "status": types.StringType,
}}

// networkServersValue — the `servers` list of a network (resource and data source).
func networkServersValue(servers []networkServerAPI) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	items := make([]attr.Value, 0, len(servers))
	for _, s := range servers {
		obj, d := types.ObjectValue(networkServerObjType.AttrTypes, map[string]attr.Value{
			"server_id": types.StringValue(s.ServerID),
			"name":      types.StringValue(s.Name),
			"ip":        stringOrNull(s.IP),
			"status":    types.StringValue(s.Status),
		})
		diags.Append(d...)
		items = append(items, obj)
	}
	list, d := types.ListValue(networkServerObjType, items)
	diags.Append(d...)
	return list, diags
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
		MarkdownDescription: "Private network (VPC / VXLAN) — an isolated RFC1918 range. Every argument forces a new network. Attach servers to it with `tres_network_attachment`.",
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
			"servers": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Servers attached to the network — however they were attached (`tres_network_attachment`, the panel or the API). Refreshed on every read.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"server_id": schema.StringAttribute{Computed: true, MarkdownDescription: "Server ID (uuid)."},
					"name":      schema.StringAttribute{Computed: true, MarkdownDescription: "Server name."},
					"ip":        schema.StringAttribute{Computed: true, MarkdownDescription: "The server's private IPv4 address in the network."},
					"status":    schema.StringAttribute{Computed: true, MarkdownDescription: "Attachment status."},
				}},
			},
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
	resp.Diagnostics.Append(r.apply(&plan, out.Network)...)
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
	resp.Diagnostics.Append(r.apply(&state, out.Network)...)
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
	resp.Diagnostics.Append(r.apply(&plan, out.Network)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *networkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state networkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/networks/"+state.ID.ValueString())); err != nil {
		detail := err.Error()
		if ErrorCode(err) == "network_in_use" {
			detail += "\n\nDetach its servers first — manage attachments with `tres_network_attachment` so Terraform detaches them before it deletes the network."
		}
		resp.Diagnostics.AddError("Network could not be deleted", detail)
	}
}

func (r *networkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *networkResource) apply(m *networkModel, api networkAPI) diag.Diagnostics {
	m.ID = types.StringValue(api.ID)
	m.Name = types.StringValue(api.Name)
	m.CIDR = types.StringValue(api.CIDR)
	m.Status = types.StringValue(api.Status)
	setProjectID(&m.ProjectID, api.ProjectID)
	var diags diag.Diagnostics
	m.Servers, diags = networkServersValue(api.Servers)
	return diags
}

var (
	_ resource.Resource                = &networkResource{}
	_ resource.ResourceWithImportState = &networkResource{}
)
