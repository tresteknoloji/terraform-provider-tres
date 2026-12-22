package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type loadBalancerCertificateResource struct{ client *Client }

func NewLoadBalancerCertificateResource() resource.Resource {
	return &loadBalancerCertificateResource{}
}

type lbCertificateModel struct {
	ID             types.String `tfsdk:"id"`
	CertificateID  types.String `tfsdk:"certificate_id"`
	LoadBalancerID types.String `tfsdk:"load_balancer_id"`
	Name           types.String `tfsdk:"name"`
	Certificate    types.String `tfsdk:"certificate"`
	PrivateKey     types.String `tfsdk:"private_key"`
	Domains        types.List   `tfsdk:"domains"`
	ExpiresAt      types.String `tfsdk:"expires_at"`
}

func (r *loadBalancerCertificateResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_certificate"
}

func (r *loadBalancerCertificateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	// PEM gövdeleri API'den okunamaz: import edilmiş (state'te boş) sertifikayı config yüzünden yeniden yükleme.
	repPEM := []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.StateValue.IsNull()
		},
		"Replaces the certificate when the PEM changes (not after an import, where the PEM is unknown).",
		"Replaces the certificate when the PEM changes (not after an import, where the PEM is unknown).",
	)}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **TLS certificate** uploaded to a `tres_load_balancer`, for `https` listeners. Changing any argument uploads a new certificate. The API refuses to delete a certificate an `https` listener still uses (HTTP 409), so replace or remove that listener first; `create_before_destroy` lets a renewed certificate take over without downtime.",
		Attributes: map[string]schema.Attribute{
			"id":               schema.StringAttribute{Computed: true, MarkdownDescription: "`<load_balancer_id>/<certificate_id>`.", PlanModifiers: keep},
			"certificate_id":   schema.StringAttribute{Computed: true, MarkdownDescription: "Certificate ID (uuid) — pass it to `tres_load_balancer_listener.certificate_id`.", PlanModifiers: keep},
			"load_balancer_id": schema.StringAttribute{Required: true, MarkdownDescription: "Load balancer ID (`tres_load_balancer.id`).", PlanModifiers: repStr},
			"name":             schema.StringAttribute{Required: true, MarkdownDescription: "Certificate name (max 120 characters).", PlanModifiers: repStr},
			"certificate":      schema.StringAttribute{Required: true, MarkdownDescription: "PEM certificate chain (`-----BEGIN CERTIFICATE-----`), leaf first.", PlanModifiers: repPEM},
			"private_key":      schema.StringAttribute{Required: true, Sensitive: true, MarkdownDescription: "Unencrypted PEM private key. Stored in the state — keep the state encrypted.", PlanModifiers: repPEM},
			"domains":          schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Domains the certificate covers, as parsed by the API."},
			"expires_at":       schema.StringAttribute{Computed: true, MarkdownDescription: "Expiry time (RFC 3339)."},
		},
	}
}

func (r *loadBalancerCertificateResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *loadBalancerCertificateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lbCertificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID := plan.LoadBalancerID.ValueString()
	body := map[string]any{
		"name":     plan.Name.ValueString(),
		"cert_pem": plan.Certificate.ValueString(),
		"key_pem":  plan.PrivateKey.ValueString(),
	}
	var out struct {
		Certificate lbCertificateAPI `json:"certificate"`
	}
	if err := r.client.Post("/load-balancers/"+lbID+"/certificates", body, &out); err != nil {
		resp.Diagnostics.AddError("Certificate could not be uploaded", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(ctx, &plan, lbID, out.Certificate)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *loadBalancerCertificateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lbCertificateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID, certID, err := splitSubID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid certificate ID", err.Error())
		return
	}
	lb, err := getLoadBalancer(r.client, lbID)
	if err != nil {
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Load balancer could not be read", err.Error())
		return
	}
	for _, c := range lb.Certificates {
		if c.ID == certID {
			resp.Diagnostics.Append(r.apply(ctx, &state, lbID, c)...)
			resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

// Update — yalnız import sonrası PEM'in state'e yazılması için çağrılır; API'ye istek gitmez.
func (r *loadBalancerCertificateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state lbCertificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Computed alanlar (domains, expires_at) plan'da bilinmiyor olabilir; state'tekiler geçerli.
	plan.ID, plan.CertificateID = state.ID, state.CertificateID
	plan.Domains, plan.ExpiresAt = state.Domains, state.ExpiresAt
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *loadBalancerCertificateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lbCertificateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID, certID, err := splitSubID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid certificate ID", err.Error())
		return
	}
	if err := r.client.Delete("/load-balancers/" + lbID + "/certificates/" + certID); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Certificate could not be deleted", err.Error())
	}
}

// ImportState — `<load_balancer_id>/<certificate_id>`. PEM gövdeleri API'den geri okunamaz; import sonrası
// ilk apply config'teki PEM'i yalnız state'e yazar (repPEM), yeniden yüklemez.
func (r *loadBalancerCertificateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	lbID, _, err := splitSubID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("load_balancer_id"), lbID)...)
}

func (r *loadBalancerCertificateResource) apply(ctx context.Context, m *lbCertificateModel, lbID string, c lbCertificateAPI) diag.Diagnostics {
	m.ID = types.StringValue(lbID + "/" + c.ID)
	m.CertificateID = types.StringValue(c.ID)
	m.LoadBalancerID = types.StringValue(lbID)
	if m.Name.IsNull() && c.Name != "" { // yalnız import'ta; aksi halde config'teki ad korunur
		m.Name = types.StringValue(c.Name)
	}
	m.ExpiresAt = types.StringValue(c.ExpiresAt)
	domains := c.Domains
	if domains == nil {
		domains = []string{}
	}
	list, diags := types.ListValueFrom(ctx, types.StringType, domains)
	m.Domains = list
	return diags
}

var (
	_ resource.Resource                = &loadBalancerCertificateResource{}
	_ resource.ResourceWithImportState = &loadBalancerCertificateResource{}
)
