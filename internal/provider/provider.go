package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// tresProvider - Tres Cloud Terraform provider. Config: endpoint + token (ya da TRES_ENDPOINT/TRES_TOKEN).
type tresProvider struct{ version string }

type providerModel struct {
	Endpoint types.String `tfsdk:"endpoint"`
	Token    types.String `tfsdk:"token"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &tresProvider{version: version} }
}

func (p *tresProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "tres"
	resp.Version = p.version
}

func (p *tresProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage Tres Cloud infrastructure with Terraform.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "API endpoint URL. Falls back to `TRES_ENDPOINT`, then to `https://tresteknoloji.com/api/v1`.",
			},
			"token": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "API token (panel › API & Terraform). Falls back to the `TRES_TOKEN` environment variable.",
			},
		},
	}
}

func (p *tresProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	endpoint := cfg.Endpoint.ValueString()
	if endpoint == "" {
		endpoint = os.Getenv("TRES_ENDPOINT")
	}
	if endpoint == "" {
		endpoint = "https://tresteknoloji.com/api/v1"
	}

	token := cfg.Token.ValueString()
	if token == "" {
		token = os.Getenv("TRES_TOKEN")
	}
	if token == "" {
		resp.Diagnostics.AddError(
			"API token eksik",
			"`token` sağlayıcı ayarında ya da TRES_TOKEN ortam değişkeninde tanımlanmalı. Panel › API & Terraform’dan üretin.",
		)
		return
	}

	client := NewClient(endpoint, token)
	client.UserAgent = "terraform-provider-tres/" + p.version
	resp.ResourceData = client
	resp.DataSourceData = client
}

func (p *tresProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewSSHKeyResource,
		NewServerResource,
		NewFloatingIPResource,
		NewFirewallResource,
		NewSnapshotResource,
		NewNetworkResource,
		NewNetworkAttachmentResource,
		NewDatabaseResource,
		NewBucketResource,
		NewObjectStorageKeyResource,
		NewVolumeResource,
		NewVolumeAttachmentResource,
		NewKubernetesResource,
		NewLoadBalancerResource,
		NewLoadBalancerListenerResource,
		NewLoadBalancerTargetResource,
		NewLoadBalancerCertificateResource,
		NewLoadBalancerTargetGroupResource,
		NewLoadBalancerRuleResource,
	}
}

func (p *tresProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		// Catalog lookups
		NewServerTypeDataSource,
		NewDatabasePlanDataSource,
		NewLoadBalancerTypeDataSource,
		NewProjectDataSource,
		// Read existing resources (reference / pre-import inspection)
		NewServerDataSource,
		NewNetworkDataSource,
		NewFirewallDataSource,
		NewFloatingIPDataSource,
		NewSSHKeyDataSource,
		NewSnapshotDataSource,
		NewDatabaseDataSource,
		NewVolumeDataSource,
		NewKubernetesDataSource,
		NewLoadBalancerDataSource,
	}
}
