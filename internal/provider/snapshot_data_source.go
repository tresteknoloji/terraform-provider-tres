package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type snapshotDataSource struct{ client *Client }

func NewSnapshotDataSource() datasource.DataSource { return &snapshotDataSource{} }

type snapshotDSModel struct {
	ID     types.String  `tfsdk:"id"`
	Label  types.String  `tfsdk:"label"`
	Kind   types.String  `tfsdk:"kind"`
	Status types.String  `tfsdk:"status"`
	SizeGb types.Float64 `tfsdk:"size_gb"`
}

func (d *snapshotDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snapshot"
}

func (d *snapshotDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **snapshot** by its ID — use it to reference the snapshot or inspect one before an import.",
		Attributes: map[string]schema.Attribute{
			"id":      schema.StringAttribute{Required: true, MarkdownDescription: "Snapshot ID (uuid)."},
			"label":   schema.StringAttribute{Computed: true, MarkdownDescription: "Label."},
			"kind":    schema.StringAttribute{Computed: true, MarkdownDescription: "Kind (`snapshot` or `backup`)."},
			"status":  schema.StringAttribute{Computed: true, MarkdownDescription: "Status."},
			"size_gb": schema.Float64Attribute{Computed: true, MarkdownDescription: "Size (GB)."},
		},
	}
}

func (d *snapshotDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *snapshotDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg snapshotDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out snapshotEnvelope
	if err := d.client.Get(ctx, "/snapshots/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Snapshot not found", err.Error())
		return
	}
	s := out.Snapshot
	cfg.Label = types.StringValue(s.Label)
	cfg.Kind = types.StringValue(s.Kind)
	cfg.Status = types.StringValue(s.Status)
	cfg.SizeGb = types.Float64Value(s.SizeGb)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &snapshotDataSource{}
