package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type kubernetesDataSource struct{ client *Client }

func NewKubernetesDataSource() datasource.DataSource { return &kubernetesDataSource{} }

type kubernetesDSModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Version           types.String `tfsdk:"version"`
	Status            types.String `tfsdk:"status"`
	HA                types.Bool   `tfsdk:"ha"`
	ControlPlaneCount types.Int64  `tfsdk:"control_plane_count"`
	APIEndpoint       types.String `tfsdk:"api_endpoint"`
	Region            types.String `tfsdk:"region"`
	Plan              types.String `tfsdk:"plan"`
	WorkerCount       types.Int64  `tfsdk:"worker_count"`
	AutoscaleEnabled  types.Bool   `tfsdk:"autoscale_enabled"`
	Created           types.String `tfsdk:"created"`
}

func (d *kubernetesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_kubernetes"
}

func (d *kubernetesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **managed Kubernetes cluster** by its ID — use it to reference a cluster or inspect one before an import. (The kubeconfig is only returned by the `tres_kubernetes` resource.)",
		Attributes: map[string]schema.Attribute{
			"id":                  schema.StringAttribute{Required: true, MarkdownDescription: "Cluster ID (uuid)."},
			"name":                schema.StringAttribute{Computed: true, MarkdownDescription: "Cluster name."},
			"version":             schema.StringAttribute{Computed: true, MarkdownDescription: "Kubernetes version."},
			"status":              schema.StringAttribute{Computed: true, MarkdownDescription: "Status."},
			"ha":                  schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the control plane is highly available."},
			"control_plane_count": schema.Int64Attribute{Computed: true, MarkdownDescription: "Number of control-plane nodes."},
			"api_endpoint":        schema.StringAttribute{Computed: true, MarkdownDescription: "Kubernetes API + application ingress IP."},
			"region":              schema.StringAttribute{Computed: true, MarkdownDescription: "Region."},
			"plan":                schema.StringAttribute{Computed: true, MarkdownDescription: "Control-plane tier name."},
			"worker_count":        schema.Int64Attribute{Computed: true, MarkdownDescription: "Current worker node count (default pool)."},
			"autoscale_enabled":   schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the default pool autoscales."},
			"created":             schema.StringAttribute{Computed: true, MarkdownDescription: "Creation timestamp."},
		},
	}
}

func (d *kubernetesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *kubernetesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg kubernetesDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out k8sEnvelope
	if err := d.client.Get(ctx, "/kubernetes/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Cluster not found", err.Error())
		return
	}
	c := out.Cluster
	cfg.Name = types.StringValue(c.Name)
	cfg.Version = types.StringValue(c.Version)
	cfg.Status = types.StringValue(c.Status)
	cfg.HA = types.BoolValue(c.HA)
	cfg.ControlPlaneCount = types.Int64Value(c.ControlPlaneCount)
	cfg.APIEndpoint = types.StringValue(c.APIEndpoint)
	cfg.Region = types.StringValue(c.Region)
	cfg.Plan = types.StringValue(c.Plan)
	cfg.Created = types.StringValue(c.Created)
	if len(c.NodePools) > 0 {
		cfg.WorkerCount = types.Int64Value(c.NodePools[0].NodeCount)
		cfg.AutoscaleEnabled = types.BoolValue(c.NodePools[0].AutoscaleEnabled)
	} else {
		cfg.WorkerCount = types.Int64Value(0)
		cfg.AutoscaleEnabled = types.BoolValue(false)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &kubernetesDataSource{}
