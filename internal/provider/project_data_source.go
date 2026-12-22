package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type projectDataSource struct{ client *Client }

func NewProjectDataSource() datasource.DataSource { return &projectDataSource{} }

type projectDSModel struct {
	ID          types.Int64  `tfsdk:"id"`
	UUID        types.String `tfsdk:"uuid"`
	Name        types.String `tfsdk:"name"`
	Default     types.Bool   `tfsdk:"default"`
	Description types.String `tfsdk:"description"`
	IsDefault   types.Bool   `tfsdk:"is_default"`
	Created     types.String `tfsdk:"created"`
}

type projectAPI struct {
	ID          int64  `json:"id"`
	UUID        string `json:"uuid"`
	Name        string `json:"name"`
	Description string `json:"description"`
	IsDefault   bool   `json:"is_default"`
	Created     string `json:"created"`
}

type projectEnvelope struct {
	Project projectAPI `json:"project"`
}

type projectsResp struct {
	Projects []projectAPI `json:"projects"`
}

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up a **project** — by `id`, by the `uuid` shown in the panel URL, by `name`, or the account's default project (`default = true`). Use its `id` as `project_id` on servers, networks, volumes, databases, load balancers and Kubernetes clusters.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.Int64Attribute{Optional: true, Computed: true, MarkdownDescription: "Project ID (integer) — the value `project_id` arguments take."},
			"uuid":        schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Project uuid (as shown in the panel URL)."},
			"name":        schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Project name (exact match; case-insensitive if there is no exact match). Must be unique on the account."},
			"default":     schema.BoolAttribute{Optional: true, MarkdownDescription: "Set to `true` to select the account's default project."},
			"description": schema.StringAttribute{Computed: true, MarkdownDescription: "Project description."},
			"is_default":  schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether this is the account's default project (resources without a `project_id` land here)."},
			"created":     schema.StringAttribute{Computed: true, MarkdownDescription: "Creation timestamp."},
		},
	}
}

func (d *projectDataSource) ConfigValidators(_ context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(
			path.MatchRoot("id"),
			path.MatchRoot("uuid"),
			path.MatchRoot("name"),
			path.MatchRoot("default"),
		),
	}
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg projectDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var (
		p   projectAPI
		err error
	)
	switch {
	case known(cfg.ID):
		p, err = d.byRef(ctx, strconv.FormatInt(cfg.ID.ValueInt64(), 10))
	case known(cfg.UUID):
		p, err = d.byRef(ctx, cfg.UUID.ValueString())
	case known(cfg.Name):
		p, err = d.byName(ctx, cfg.Name.ValueString())
	case known(cfg.Default) && cfg.Default.ValueBool():
		p, err = d.defaultProject(ctx)
	default:
		resp.Diagnostics.AddError("No project selector", "Set one of `id`, `uuid`, `name` or `default = true`.")
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Project not found", err.Error())
		return
	}

	cfg.ID = types.Int64Value(p.ID)
	cfg.UUID = types.StringValue(p.UUID)
	cfg.Name = types.StringValue(p.Name)
	cfg.Description = types.StringValue(p.Description)
	cfg.IsDefault = types.BoolValue(p.IsDefault)
	cfg.Created = types.StringValue(p.Created)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

func (d *projectDataSource) byRef(ctx context.Context, ref string) (projectAPI, error) {
	var out projectEnvelope
	if err := d.client.Get(ctx, "/projects/"+ref, &out); err != nil {
		if IsNotFound(err) {
			return projectAPI{}, fmt.Errorf("no project %q on this account", ref)
		}
		return projectAPI{}, err
	}
	return out.Project, nil
}

func (d *projectDataSource) list(ctx context.Context) ([]projectAPI, error) {
	var out projectsResp
	if err := d.client.Get(ctx, "/projects", &out); err != nil {
		return nil, err
	}
	return out.Projects, nil
}

func (d *projectDataSource) byName(ctx context.Context, name string) (projectAPI, error) {
	all, err := d.list(ctx)
	if err != nil {
		return projectAPI{}, err
	}
	var exact, folded []projectAPI
	for _, p := range all {
		switch {
		case p.Name == name:
			exact = append(exact, p)
		case strings.EqualFold(p.Name, name):
			folded = append(folded, p)
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = folded
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		names := make([]string, 0, len(all))
		for _, p := range all {
			names = append(names, p.Name)
		}
		return projectAPI{}, fmt.Errorf("no project named %q (projects: %s)", name, strings.Join(names, ", "))
	default:
		return projectAPI{}, fmt.Errorf("%d projects are named %q — select one by `id` or `uuid` instead", len(matches), name)
	}
}

func (d *projectDataSource) defaultProject(ctx context.Context) (projectAPI, error) {
	all, err := d.list(ctx)
	if err != nil {
		return projectAPI{}, err
	}
	for _, p := range all {
		if p.IsDefault {
			return p, nil
		}
	}
	return projectAPI{}, fmt.Errorf("the account has no default project yet (one is created with the first resource)")
}

var (
	_ datasource.DataSource                     = &projectDataSource{}
	_ datasource.DataSourceWithConfigValidators = &projectDataSource{}
)
