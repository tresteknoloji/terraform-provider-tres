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

type objectStorageKeyResource struct{ client *Client }

func NewObjectStorageKeyResource() resource.Resource { return &objectStorageKeyResource{} }

type osKeyModel struct {
	ID        types.String `tfsdk:"id"`
	Label     types.String `tfsdk:"label"`
	AccessKey types.String `tfsdk:"access_key"`
	SecretKey types.String `tfsdk:"secret_key"`
	Endpoint  types.String `tfsdk:"endpoint"`
	Region    types.String `tfsdk:"region"`
}

type osKeyAPI struct {
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	Label     string `json:"label"`
}

// createKey yanıtı: { "access_key": { access_key, secret_key, label } }
type osKeyCreateResp struct {
	AccessKey osKeyAPI `json:"access_key"`
}

// keys listesi: { "access_keys": [ { access_key, label } ] }  (secret DÖNMEZ)
type osKeysListResp struct {
	AccessKeys []osKeyAPI `json:"access_keys"`
}

func (r *objectStorageKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_object_storage_key"
}

func (r *objectStorageKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	usfStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An S3 access key. Use `access_key` + `secret_key` + `endpoint` + `region` to connect the standard `aws` provider to Tres object storage. The `secret_key` is only returned on creation (keep it encrypted in state).",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{Computed: true, PlanModifiers: usfStr},
			"label":      schema.StringAttribute{Optional: true, MarkdownDescription: "Label identifying the key (set on creation)."},
			"access_key": schema.StringAttribute{Computed: true, MarkdownDescription: "Access key (`AWS_ACCESS_KEY_ID`).", PlanModifiers: usfStr},
			"secret_key": schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "Secret key (`AWS_SECRET_ACCESS_KEY`) — only returned on creation.", PlanModifiers: usfStr},
			"endpoint":   schema.StringAttribute{Computed: true, MarkdownDescription: "S3 endpoint (for the `aws` provider).", PlanModifiers: usfStr},
			"region":     schema.StringAttribute{Computed: true, MarkdownDescription: "S3 region (for the `aws` provider).", PlanModifiers: usfStr},
		},
	}
}

func (r *objectStorageKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *objectStorageKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan osKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := map[string]any{}
	if !plan.Label.IsNull() {
		body["label"] = plan.Label.ValueString()
	}

	var out osKeyCreateResp
	if err := r.client.Post(ctx, "/object-storage/keys", body, &out); err != nil {
		resp.Diagnostics.AddError("Erişim anahtarı oluşturulamadı", err.Error())
		return
	}
	if out.AccessKey.AccessKey == "" {
		resp.Diagnostics.AddError("Beklenmeyen yanıt", "API erişim anahtarı döndürmedi.")
		return
	}

	plan.ID = types.StringValue(out.AccessKey.AccessKey)
	plan.AccessKey = types.StringValue(out.AccessKey.AccessKey)
	plan.SecretKey = types.StringValue(out.AccessKey.SecretKey) // yalnız burada döner
	r.setEndpoint(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *objectStorageKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state osKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out osKeysListResp
	if err := r.client.Get(ctx, "/object-storage/keys", &out); err != nil {
		resp.Diagnostics.AddError("Erişim anahtarları okunamadı", err.Error())
		return
	}
	found := false
	for _, k := range out.AccessKeys {
		if k.AccessKey == state.AccessKey.ValueString() {
			found = true
			break
		}
	}
	if !found {
		resp.State.RemoveResource(ctx) // anahtar silinmiş
		return
	}
	// secret_key ve label state'te kalır (secret geri dönmez; label config-otoriter).
	r.setEndpoint(ctx, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *objectStorageKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Yalnız label değişebilir; anahtarı yeniden adlandırma API'si yok → config-otoriter (döndürmez).
	// access_key/secret_key/endpoint/region UseStateForUnknown ile korunur.
	var plan osKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *objectStorageKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state osKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/object-storage/keys/"+state.AccessKey.ValueString())); err != nil {
		resp.Diagnostics.AddError("Erişim anahtarı silinemedi", err.Error())
	}
}

func (r *objectStorageKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// access_key ile içe aktar; secret_key geri alınamaz (yalnız oluşturmada döner).
	resource.ImportStatePassthroughID(ctx, path.Root("access_key"), req, resp)
}

// setEndpoint — bağlantı için S3 endpoint + bölgeyi doldurur (ölümcül değil; okunamazsa boş + uyarı,
// böylece oluşturulan anahtar state'ten düşüp orphan olmaz).
func (r *objectStorageKeyResource) setEndpoint(ctx context.Context, m *osKeyModel, diags *diag.Diagnostics) {
	out, err := osBuckets(ctx, r.client)
	if err != nil {
		diags.AddWarning("Bağlantı bilgisi okunamadı", "endpoint/region boş bırakıldı: "+err.Error())
		m.Endpoint = types.StringValue("")
		m.Region = types.StringValue("")
		return
	}
	m.Endpoint = types.StringValue(out.Endpoint.S3Endpoint)
	m.Region = types.StringValue(out.Endpoint.Region)
}

var (
	_ resource.Resource                = &objectStorageKeyResource{}
	_ resource.ResourceWithImportState = &objectStorageKeyResource{}
)
