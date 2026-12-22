package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type lbCertificateResource struct{ client *Client }

func NewLoadBalancerCertificateResource() resource.Resource { return &lbCertificateResource{} }

type lbCertificateModel struct {
	ID             types.String `tfsdk:"id"`
	LoadBalancerID types.String `tfsdk:"load_balancer_id"`
	CertificateID  types.String `tfsdk:"certificate_id"`
	Name           types.String `tfsdk:"name"`
	CertificatePEM types.String `tfsdk:"certificate_pem"`
	PrivateKeyPEM  types.String `tfsdk:"private_key_pem"`
	Domains        types.List   `tfsdk:"domains"`
	ExpiresAt      types.String `tfsdk:"expires_at"`
}

type lbCertificateEnvelope struct {
	Certificate lbCertificateAPI `json:"certificate"`
}

func (r *lbCertificateResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_certificate"
}

func (r *lbCertificateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	adopt := []planmodifier.String{replaceUnlessImportedString{}}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **TLS certificate** uploaded to a `tres_load_balancer`, used by `https` listeners (`certificate_id`). The key is stored encrypted and never returned by the API. Certificates cannot be edited — a new certificate or key replaces the resource, and the `https` listeners that use it are recreated with it. A certificate that is still used by a listener cannot be deleted.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<load_balancer_id>/<certificate_id>`.",
				PlanModifiers:       keep,
			},
			"load_balancer_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "ID of the `tres_load_balancer`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"certificate_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Certificate ID (uuid) — use it as `certificate_id` of an `https` listener.",
				PlanModifiers:       keep,
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Display name.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 120)},
			},
			"certificate_pem": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "PEM certificate (`-----BEGIN CERTIFICATE-----`); append intermediate certificates after the leaf.",
				PlanModifiers:       adopt,
			},
			"private_key_pem": schema.StringAttribute{
				Required:            true,
				Sensitive:           true,
				MarkdownDescription: "PEM private key matching the certificate (unencrypted). Stored encrypted; never returned.",
				PlanModifiers:       adopt,
			},
			"domains": schema.ListAttribute{
				ElementType:         types.StringType,
				Computed:            true,
				MarkdownDescription: "Domains covered (subject CN + DNS SANs).",
				PlanModifiers:       []planmodifier.List{listplanmodifier.UseStateForUnknown()},
			},
			"expires_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Expiry timestamp.",
				PlanModifiers:       keep,
			},
		},
	}
}

func (r *lbCertificateResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *lbCertificateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lbCertificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID := plan.LoadBalancerID.ValueString()
	body := map[string]any{
		"name":     plan.Name.ValueString(),
		"cert_pem": plan.CertificatePEM.ValueString(),
		"key_pem":  plan.PrivateKeyPEM.ValueString(),
	}
	var out lbCertificateEnvelope
	if err := r.client.Post(ctx, "/load-balancers/"+lbID+"/certificates", body, &out); err != nil {
		resp.Diagnostics.AddError("Certificate could not be uploaded", err.Error())
		return
	}
	plan.ID = types.StringValue(joinID(lbID, out.Certificate.ID))
	resp.Diagnostics.Append(applyCertificate(ctx, &plan, out.Certificate)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbCertificateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lbCertificateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<certificate_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	lb, err := getLoadBalancer(ctx, r.client, parts[0])
	if err != nil {
		handleReadError(ctx, resp, err, "Load balancer certificate")
		return
	}
	for _, c := range lb.Certificates {
		if c.ID == parts[1] {
			state.LoadBalancerID = types.StringValue(parts[0])
			resp.Diagnostics.Append(applyCertificate(ctx, &state, c)...)
			resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx) // deleted outside Terraform
}

// Update — every argument forces a replacement; the only in-place change is adopting the PEMs right
// after an import (the API never returns them).
func (r *lbCertificateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan lbCertificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(clearImported(ctx, resp.Private)...)
}

func (r *lbCertificateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lbCertificateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<certificate_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/load-balancers/"+parts[0]+"/certificates/"+parts[1])); err != nil {
		detail := err.Error()
		if IsConflict(err) {
			detail += "\n\nThe certificate is still used by an https listener — remove or change that listener first."
		}
		resp.Diagnostics.AddError("Certificate could not be deleted", detail)
	}
}

func (r *lbCertificateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "<load_balancer_id>/<certificate_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("load_balancer_id"), parts[0])...)
	markImported(ctx, resp)
}

func applyCertificate(ctx context.Context, m *lbCertificateModel, c lbCertificateAPI) diag.Diagnostics {
	m.CertificateID = types.StringValue(c.ID)
	m.Name = types.StringValue(c.Name)
	m.ExpiresAt = types.StringValue(c.ExpiresAt)
	domains := c.Domains
	if domains == nil {
		domains = []string{}
	}
	list, d := types.ListValueFrom(ctx, types.StringType, domains)
	m.Domains = list
	return d
}

var (
	_ resource.Resource                = &lbCertificateResource{}
	_ resource.ResourceWithImportState = &lbCertificateResource{}
)
