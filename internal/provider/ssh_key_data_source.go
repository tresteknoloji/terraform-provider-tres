package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type sshKeyDataSource struct{ client *Client }

func NewSSHKeyDataSource() datasource.DataSource { return &sshKeyDataSource{} }

type sshKeyDSModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	PublicKey   types.String `tfsdk:"public_key"`
	Fingerprint types.String `tfsdk:"fingerprint"`
}

func (d *sshKeyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (d *sshKeyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **SSH key** by its ID — handy for attaching it to a server (`ssh_keys = [data.tres_ssh_key.x.id]`).",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Required: true, MarkdownDescription: "SSH key ID."},
			"name":        schema.StringAttribute{Computed: true, MarkdownDescription: "Key name."},
			"public_key":  schema.StringAttribute{Computed: true, MarkdownDescription: "Public key material."},
			"fingerprint": schema.StringAttribute{Computed: true, MarkdownDescription: "Key fingerprint."},
		},
	}
}

func (d *sshKeyDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *sshKeyDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg sshKeyDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out sshKeyEnvelope
	if err := d.client.Get(ctx, "/ssh-keys/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("SSH key not found", err.Error())
		return
	}
	k := out.SSHKey
	cfg.Name = types.StringValue(k.Name)
	cfg.PublicKey = types.StringValue(k.PublicKey)
	cfg.Fingerprint = types.StringValue(k.Fingerprint)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &sshKeyDataSource{}
