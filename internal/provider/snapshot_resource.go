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

type snapshotResource struct{ client *Client }

func NewSnapshotResource() resource.Resource { return &snapshotResource{} }

type snapshotModel struct {
	ID     types.String  `tfsdk:"id"`
	Server types.String  `tfsdk:"server"`
	Label  types.String  `tfsdk:"label"`
	Kind   types.String  `tfsdk:"kind"`
	Status types.String  `tfsdk:"status"`
	SizeGb types.Float64 `tfsdk:"size_gb"`
}

type snapshotAPI struct {
	ID     string  `json:"id"`
	Label  string  `json:"label"`
	Kind   string  `json:"kind"`
	Status string  `json:"status"`
	SizeGb float64 `json:"size_gb"`
}

type snapshotEnvelope struct {
	Snapshot snapshotAPI `json:"snapshot"`
}

func (r *snapshotResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snapshot"
}

func (r *snapshotResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "Sunucu anlık görüntüsü (snapshot).",
		Attributes: map[string]schema.Attribute{
			"id":      schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"server":  schema.StringAttribute{Required: true, Description: "Kaynak sunucu uuid’si.", PlanModifiers: repStr},
			"label":   schema.StringAttribute{Optional: true, Computed: true, Description: "Etiket (boşsa API üretir).", PlanModifiers: repStr},
			"kind":    schema.StringAttribute{Computed: true},
			"status":  schema.StringAttribute{Computed: true},
			"size_gb": schema.Float64Attribute{Computed: true},
		},
	}
}

func (r *snapshotResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *snapshotResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan snapshotModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"server": plan.Server.ValueString()}
	if !plan.Label.IsNull() {
		body["label"] = plan.Label.ValueString()
	}
	var out snapshotEnvelope
	if err := r.client.Post("/snapshots", body, &out); err != nil {
		resp.Diagnostics.AddError("Snapshot alınamadı", err.Error())
		return
	}
	r.apply(&plan, out.Snapshot)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *snapshotResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state snapshotModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out snapshotEnvelope
	if err := r.client.Get("/snapshots/"+state.ID.ValueString(), &out); err != nil {
		resp.State.RemoveResource(ctx)
		return
	}
	r.apply(&state, out.Snapshot)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *snapshotResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan snapshotModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *snapshotResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state snapshotModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete("/snapshots/" + state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Snapshot silinemedi", err.Error())
	}
}

func (r *snapshotResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *snapshotResource) apply(m *snapshotModel, api snapshotAPI) {
	m.ID = types.StringValue(api.ID)
	m.Label = types.StringValue(api.Label)
	m.Kind = types.StringValue(api.Kind)
	m.Status = types.StringValue(api.Status)
	m.SizeGb = types.Float64Value(api.SizeGb)
}

var (
	_ resource.Resource                = &snapshotResource{}
	_ resource.ResourceWithImportState = &snapshotResource{}
)
