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

type sshKeyResource struct{ client *Client }

func NewSSHKeyResource() resource.Resource { return &sshKeyResource{} }

type sshKeyModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	PublicKey   types.String `tfsdk:"public_key"`
	Fingerprint types.String `tfsdk:"fingerprint"`
}

type sshKeyEnvelope struct {
	SSHKey sshKeyAPI `json:"ssh_key"`
}

type sshKeyAPI struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
}

func (r *sshKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (r *sshKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An SSH key — log in to servers with a key instead of a password.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{Required: true, MarkdownDescription: "Key name."},
			"public_key": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Public SSH key (`ssh-ed25519` / `ssh-rsa` …).",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"fingerprint": schema.StringAttribute{Computed: true, MarkdownDescription: "SHA256 fingerprint."},
		},
	}
}

func (r *sshKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *sshKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out sshKeyEnvelope
	if err := r.client.Post("/ssh-keys", map[string]any{
		"name":       plan.Name.ValueString(),
		"public_key": plan.PublicKey.ValueString(),
	}, &out); err != nil {
		resp.Diagnostics.AddError("SSH anahtarı oluşturulamadı", err.Error())
		return
	}
	r.apply(&plan, out.SSHKey)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *sshKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out sshKeyEnvelope
	if err := r.client.Get("/ssh-keys/"+state.ID.ValueString(), &out); err != nil {
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx) // 404 → state'ten düş (drift)
			return
		}
		resp.Diagnostics.AddError("Could not read resource", err.Error())
		return
	}
	r.apply(&state, out.SSHKey)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *sshKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// public_key RequiresReplace; başka güncellenebilir alan yok — planı state'e yaz.
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *sshKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete("/ssh-keys/" + state.ID.ValueString()); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("SSH anahtarı silinemedi", err.Error())
	}
}

func (r *sshKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *sshKeyResource) apply(m *sshKeyModel, api sshKeyAPI) {
	m.ID = types.StringValue(fmt.Sprintf("%d", api.ID))
	m.Name = types.StringValue(api.Name)
	// public_key kullanıcı girdisi (RequiresReplace) — API normalizasyonu drift/inconsistent-result
	// üretmesin diye EZME; yalnız import'ta (boşken) API'den doldur.
	if m.PublicKey.IsNull() || m.PublicKey.ValueString() == "" {
		m.PublicKey = types.StringValue(api.PublicKey)
	}
	m.Fingerprint = types.StringValue(api.Fingerprint)
}

var (
	_ resource.Resource                = &sshKeyResource{}
	_ resource.ResourceWithImportState = &sshKeyResource{}
)
