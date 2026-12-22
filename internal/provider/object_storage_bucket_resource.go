package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const bytesPerGB = 1024 * 1024 * 1024

// ---- paylaşılan Object Storage tipleri/yardımcıları (bucket + access key kaynakları kullanır) ----

type osEndpoint struct {
	S3Endpoint string `json:"s3_endpoint"`
	Region     string `json:"region"`
}

type osBucketAPI struct {
	Name string `json:"name"`
}

type osBucketsResp struct {
	Endpoint osEndpoint    `json:"endpoint"`
	Buckets  []osBucketAPI `json:"buckets"`
}

// osBuckets — endpoint bilgisi + bucket listesini getirir (bağlantı bilgisi burada döner).
func osBuckets(ctx context.Context, c *Client) (osBucketsResp, error) {
	var out osBucketsResp
	err := c.Get(ctx, "/object-storage/buckets", &out)
	return out, err
}

// ---- tres_bucket ----

type bucketResource struct{ client *Client }

func NewBucketResource() resource.Resource { return &bucketResource{} }

type bucketModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Public       types.Bool   `tfsdk:"public"`
	QuotaGb      types.Int64  `tfsdk:"quota_gb"`
	ForceDestroy types.Bool   `tfsdk:"force_destroy"`
	Endpoint     types.String `tfsdk:"endpoint"`
	Region       types.String `tfsdk:"region"`
}

func (r *bucketResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bucket"
}

func (r *bucketResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	usfStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An S3-compatible object storage bucket. The name and settings are fixed at creation (there are no update endpoints — changing them recreates the bucket). Manage objects and policies with the standard `aws` provider, using the returned `endpoint` + `region` and a `tres_object_storage_key`.",
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{Computed: true, PlanModifiers: usfStr},
			"name": schema.StringAttribute{Required: true, MarkdownDescription: "Bucket name (3-63 characters; lowercase letters, digits, dots, hyphens).", PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"public": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Public read access (defaults to `false`).",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"quota_gb": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Size quota (GB). Unlimited if omitted.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"force_destroy": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "If `true`, the bucket is deleted even when it is not empty (defaults to `false` — a non-empty bucket is not deleted and data is preserved).",
			},
			"endpoint": schema.StringAttribute{Computed: true, MarkdownDescription: "S3 endpoint (for the `aws` provider).", PlanModifiers: usfStr},
			"region":   schema.StringAttribute{Computed: true, MarkdownDescription: "S3 region (for the `aws` provider).", PlanModifiers: usfStr},
		},
	}
}

func (r *bucketResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *bucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan bucketModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := map[string]any{
		"name":        plan.Name.ValueString(),
		"public":      plan.Public.ValueBool(),
		"quota_bytes": plan.QuotaGb.ValueInt64() * bytesPerGB, // 0 = sınırsız
	}
	if err := r.client.Post(ctx, "/object-storage/buckets", body, nil); err != nil {
		resp.Diagnostics.AddError("Bucket oluşturulamadı", err.Error())
		return
	}

	// Bucket oluştu — endpoint okunamasa bile state'e YAZ (orphan olmasın); endpoint sonraki okumada dolar.
	plan.ID = types.StringValue(plan.Name.ValueString())
	if out, err := osBuckets(ctx, r.client); err != nil {
		resp.Diagnostics.AddWarning("Bağlantı bilgisi okunamadı", "endpoint/region boş bırakıldı: "+err.Error())
		plan.Endpoint = types.StringValue("")
		plan.Region = types.StringValue("")
	} else {
		plan.Endpoint = types.StringValue(out.Endpoint.S3Endpoint)
		plan.Region = types.StringValue(out.Endpoint.Region)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *bucketResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state bucketModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := osBuckets(ctx, r.client)
	if err != nil {
		resp.Diagnostics.AddError("Bucket'lar okunamadı", err.Error())
		return
	}
	found := false
	for _, b := range out.Buckets {
		if b.Name == state.Name.ValueString() {
			found = true
			break
		}
	}
	if !found {
		resp.State.RemoveResource(ctx) // bucket silinmiş
		return
	}
	state.ID = types.StringValue(state.Name.ValueString())
	state.Endpoint = types.StringValue(out.Endpoint.S3Endpoint)
	state.Region = types.StringValue(out.Endpoint.Region)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *bucketResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// name/public/quota_gb RequiresReplace; yalnız force_destroy yerinde değişir → planı state'e yaz.
	var plan bucketModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *bucketResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state bucketModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	path := "/object-storage/buckets/" + state.Name.ValueString()
	if state.ForceDestroy.ValueBool() {
		path += "?force=true"
	}
	if err := ignoreNotFound(r.client.Delete(ctx, path)); err != nil {
		resp.Diagnostics.AddError("Bucket silinemedi", err.Error())
	}
}

func (r *bucketResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Bucket kimliği = adı.
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
}

var (
	_ resource.Resource                = &bucketResource{}
	_ resource.ResourceWithImportState = &bucketResource{}
)
