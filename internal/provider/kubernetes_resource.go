package provider

import (
	"context"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type kubernetesResource struct{ client *Client }

func NewKubernetesResource() resource.Resource { return &kubernetesResource{} }

type kubernetesModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	PlanID           types.Int64  `tfsdk:"plan_id"`
	Location         types.String `tfsdk:"location"`
	Version          types.String `tfsdk:"version"`
	HA               types.Bool   `tfsdk:"ha"`
	WorkerVCPU       types.Int64  `tfsdk:"worker_vcpu"`
	WorkerRAMMb      types.Int64  `tfsdk:"worker_ram_mb"`
	WorkerDiskGb     types.Int64  `tfsdk:"worker_disk_gb"`
	WorkerCount      types.Int64  `tfsdk:"worker_count"`
	AutoscaleEnabled types.Bool   `tfsdk:"autoscale_enabled"`
	MinNodes         types.Int64  `tfsdk:"min_nodes"`
	MaxNodes         types.Int64  `tfsdk:"max_nodes"`
	ProjectID        types.Int64  `tfsdk:"project_id"`
	Status           types.String `tfsdk:"status"`
	APIEndpoint      types.String `tfsdk:"api_endpoint"`
	Region           types.String `tfsdk:"region"`
	NodePoolID       types.Int64  `tfsdk:"node_pool_id"`
	Kubeconfig       types.String `tfsdk:"kubeconfig"`
	Created          types.String `tfsdk:"created"`
}

type k8sNodePoolAPI struct {
	ID               int64   `json:"id"`
	Name             string  `json:"name"`
	VCPU             int64   `json:"vcpu"`
	RAMGb            float64 `json:"ram_gb"`
	DiskGb           int64   `json:"disk_gb"`
	NodeCount        int64   `json:"node_count"`
	AutoscaleEnabled bool    `json:"autoscale_enabled"`
	MinNodes         int64   `json:"min_nodes"`
	MaxNodes         int64   `json:"max_nodes"`
	MonthlyPrice     float64 `json:"monthly_price"`
	Currency         string  `json:"currency"`
}

type k8sClusterAPI struct {
	ID                string           `json:"id"`
	Name              string           `json:"name"`
	Version           string           `json:"version"`
	Status            string           `json:"status"`
	HA                bool             `json:"ha"`
	ControlPlaneCount int64            `json:"control_plane_count"`
	APIEndpoint       string           `json:"api_endpoint"`
	Region            string           `json:"region"`
	Plan              string           `json:"plan"`
	NodePools         []k8sNodePoolAPI `json:"node_pools"`
	Created           string           `json:"created"`
	ProjectID         *int64           `json:"project_id"`
}

type k8sEnvelope struct {
	Cluster k8sClusterAPI `json:"kubernetes_cluster"`
}

func (r *kubernetesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_kubernetes"
}

func (r *kubernetesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	// plan_id / location / worker_* cannot be read back from the API → adopted from configuration
	// right after an import instead of forcing a new cluster.
	replInt := []planmodifier.Int64{replaceUnlessImportedInt64{}}
	adoptStr := []planmodifier.String{replaceUnlessImportedString{}}
	// UseStateForUnknown FIRST: an unconfigured name/version/ha must not read as "changed" (→ replace)
	// when the worker pool is scaled.
	replStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}
	replBool := []planmodifier.Bool{boolplanmodifier.UseStateForUnknown(), boolplanmodifier.RequiresReplace()}

	resp.Schema = schema.Schema{
		MarkdownDescription: "A managed Kubernetes cluster (RKE2, eBPF networking + Gateway API). The control plane is operated for you — a single control node is free; `ha = true` runs 3 control nodes (2 billed). Worker pools are custom-sized and billed pay-as-you-go. `worker_count` can be changed in place (scale); enable `autoscale_enabled` to let the pool scale automatically between `min_nodes` and `max_nodes` (then manage `worker_count` with `lifecycle { ignore_changes = [worker_count] }`).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Cluster name. Changing it recreates the cluster.",
				PlanModifiers:       replStr,
			},
			"plan_id": schema.Int64Attribute{
				Required:            true,
				MarkdownDescription: "Control-plane tier ID (GET `/kubernetes-types`). The first control node is free; HA adds 2 paid nodes at this tier's price. Changing it recreates the cluster.",
				PlanModifiers:       replInt,
			},
			"location": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Region slug, e.g. `tr-ist-1` (GET `/locations`). Changing it recreates the cluster.",
				PlanModifiers:       adoptStr,
			},
			"version": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Kubernetes version (GET `/kubernetes-types` → versions), e.g. `1.35`. Defaults to the latest supported. Changing it recreates the cluster.",
				PlanModifiers:       replStr,
			},
			"ha": schema.BoolAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "High availability: `true` → 3 control nodes (2 billed) + a load balancer; `false` (default) → a single free control node. Changing it recreates the cluster.",
				PlanModifiers:       replBool,
			},
			"worker_vcpu":    schema.Int64Attribute{Required: true, MarkdownDescription: "vCPU per worker node. Changing it recreates the cluster.", PlanModifiers: replInt},
			"worker_ram_mb":  schema.Int64Attribute{Required: true, MarkdownDescription: "RAM (MB) per worker node. Changing it recreates the cluster.", PlanModifiers: replInt},
			"worker_disk_gb": schema.Int64Attribute{Required: true, MarkdownDescription: "Disk (GB) per worker node. Changing it recreates the cluster.", PlanModifiers: replInt},
			"worker_count": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Number of worker nodes. Changed in place (scale up/down). If `autoscale_enabled`, add `lifecycle { ignore_changes = [worker_count] }` so the autoscaler can manage it.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"autoscale_enabled": schema.BoolAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Automatically scale the worker pool between `min_nodes` and `max_nodes` based on pod demand.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"min_nodes": schema.Int64Attribute{Optional: true, Computed: true, MarkdownDescription: "Autoscale minimum worker nodes.", PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}},
			"max_nodes": schema.Int64Attribute{Optional: true, Computed: true, MarkdownDescription: "Autoscale maximum worker nodes.", PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}},
			"project_id": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: projectIDDescription,
				PlanModifiers:       projectIDModifiers(),
			},
			"status":       schema.StringAttribute{Computed: true, MarkdownDescription: "Cluster status (e.g. `bootstrapping`, `active`)."},
			"api_endpoint": schema.StringAttribute{Computed: true, MarkdownDescription: "Kubernetes API + application ingress IP.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"region":       schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"node_pool_id": schema.Int64Attribute{Computed: true, MarkdownDescription: "Default worker pool ID.", PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}},
			"kubeconfig":   schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "kubeconfig (YAML). Empty until the cluster is active; populated on the next refresh.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"created":      schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		},
	}
}

func (r *kubernetesResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *kubernetesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan kubernetesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := map[string]any{
		"plan_id":        plan.PlanID.ValueInt64(),
		"location":       plan.Location.ValueString(),
		"worker_vcpu":    plan.WorkerVCPU.ValueInt64(),
		"worker_ram_mb":  plan.WorkerRAMMb.ValueInt64(),
		"worker_disk_gb": plan.WorkerDiskGb.ValueInt64(),
	}
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		body["name"] = plan.Name.ValueString()
	}
	if !plan.Version.IsNull() && !plan.Version.IsUnknown() {
		body["version"] = plan.Version.ValueString()
	}
	if !plan.HA.IsNull() && !plan.HA.IsUnknown() {
		body["ha"] = plan.HA.ValueBool()
	}
	if !plan.WorkerCount.IsNull() && !plan.WorkerCount.IsUnknown() {
		body["worker_count"] = plan.WorkerCount.ValueInt64()
	}
	if !plan.AutoscaleEnabled.IsNull() && !plan.AutoscaleEnabled.IsUnknown() {
		body["autoscale_enabled"] = plan.AutoscaleEnabled.ValueBool()
	}
	if !plan.MinNodes.IsNull() && !plan.MinNodes.IsUnknown() {
		body["min_nodes"] = plan.MinNodes.ValueInt64()
	}
	if !plan.MaxNodes.IsNull() && !plan.MaxNodes.IsUnknown() {
		body["max_nodes"] = plan.MaxNodes.ValueInt64()
	}
	if known(plan.ProjectID) {
		body["project_id"] = plan.ProjectID.ValueInt64()
	}

	var out k8sEnvelope
	if err := r.client.Post(ctx, "/kubernetes", body, &out); err != nil {
		resp.Diagnostics.AddError("Küme oluşturulamadı", err.Error())
		return
	}
	r.apply(&plan, out.Cluster)
	plan.Kubeconfig = types.StringValue("") // provizyon sürerken hazır değil; sonraki refresh doldurur

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *kubernetesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state kubernetesModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out k8sEnvelope
	if err := r.client.Get(ctx, "/kubernetes/"+state.ID.ValueString(), &out); err != nil {
		handleReadError(ctx, resp, err, "Kubernetes cluster")
		return
	}
	r.apply(&state, out.Cluster)

	// kubeconfig hazırsa çek (best-effort; hazır değilse önceki değeri koru).
	if kc, err := r.client.GetRaw(ctx, "/kubernetes/"+state.ID.ValueString()+"/kubeconfig"); err == nil && kc != "" {
		state.Kubeconfig = types.StringValue(kc)
	} else if state.Kubeconfig.IsNull() || state.Kubeconfig.IsUnknown() {
		state.Kubeconfig = types.StringValue("")
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *kubernetesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state kubernetesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	poolID := state.NodePoolID.ValueInt64()

	// Worker sayısı değiştiyse elle ölçekle.
	if !plan.WorkerCount.IsNull() && !plan.WorkerCount.IsUnknown() && plan.WorkerCount.ValueInt64() != state.WorkerCount.ValueInt64() {
		body := map[string]any{"node_count": plan.WorkerCount.ValueInt64()}
		if err := r.client.Post(ctx, "/kubernetes/"+id+"/node-pools/"+i64(poolID)+"/actions/scale", body, nil); err != nil {
			resp.Diagnostics.AddError("Havuz ölçeklenemedi", err.Error())
			return
		}
	}

	// Otomatik ölçekleme ayarı değiştiyse güncelle.
	if boolChanged(plan.AutoscaleEnabled, state.AutoscaleEnabled) || int64Changed(plan.MinNodes, state.MinNodes) || int64Changed(plan.MaxNodes, state.MaxNodes) {
		body := map[string]any{"enabled": plan.AutoscaleEnabled.ValueBool()}
		if !plan.MinNodes.IsNull() && !plan.MinNodes.IsUnknown() {
			body["min_nodes"] = plan.MinNodes.ValueInt64()
		}
		if !plan.MaxNodes.IsNull() && !plan.MaxNodes.IsUnknown() {
			body["max_nodes"] = plan.MaxNodes.ValueInt64()
		}
		if err := r.client.Post(ctx, "/kubernetes/"+id+"/node-pools/"+i64(poolID)+"/actions/autoscale", body, nil); err != nil {
			resp.Diagnostics.AddError("Otomatik ölçekleme güncellenemedi", err.Error())
			return
		}
	}

	// Güncel durumu tazele (computed alanlar bilinir olmalı).
	var out k8sEnvelope
	if err := r.client.Get(ctx, "/kubernetes/"+id, &out); err != nil {
		resp.Diagnostics.AddError("Güncel durum okunamadı", err.Error())
		return
	}
	r.apply(&plan, out.Cluster)
	if kc, err := r.client.GetRaw(ctx, "/kubernetes/"+id+"/kubeconfig"); err == nil && kc != "" {
		plan.Kubeconfig = types.StringValue(kc)
	} else {
		plan.Kubeconfig = state.Kubeconfig
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(clearImported(ctx, resp.Private)...)
}

func (r *kubernetesResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state kubernetesModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/kubernetes/"+state.ID.ValueString())); err != nil {
		resp.Diagnostics.AddError("Küme silinemedi", err.Error())
	}
}

func (r *kubernetesResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importStateWithAdoption(ctx, req, resp, path.Root("id"))
}

// apply — API alanlarını modele işler. plan_id/location/worker_vcpu/worker_ram_mb/worker_disk_gb/project_id
// KULLANICI girdisidir (config-otoriter, create-only) → EZİLMEZ. Değişebilen havuz alanları (node_count,
// autoscale) API'den senkronlanır.
func (r *kubernetesResource) apply(m *kubernetesModel, api k8sClusterAPI) {
	m.ID = types.StringValue(api.ID)
	m.Name = types.StringValue(api.Name)
	m.Version = types.StringValue(api.Version)
	m.HA = types.BoolValue(api.HA)
	m.Status = types.StringValue(api.Status)
	m.APIEndpoint = types.StringValue(api.APIEndpoint)
	m.Region = types.StringValue(api.Region)
	m.Created = types.StringValue(api.Created)
	setProjectID(&m.ProjectID, api.ProjectID)

	if len(api.NodePools) > 0 {
		p := api.NodePools[0]
		m.NodePoolID = types.Int64Value(p.ID)
		m.WorkerCount = types.Int64Value(p.NodeCount)
		m.AutoscaleEnabled = types.BoolValue(p.AutoscaleEnabled)
		m.MinNodes = types.Int64Value(p.MinNodes)
		m.MaxNodes = types.Int64Value(p.MaxNodes)
	}
}

// i64 — int64 → string (rota parçası).
func i64(v int64) string {
	return strconv.FormatInt(v, 10)
}

func boolChanged(a, b types.Bool) bool {
	if a.IsNull() || a.IsUnknown() {
		return false
	}
	return a.ValueBool() != b.ValueBool()
}

func int64Changed(a, b types.Int64) bool {
	if a.IsNull() || a.IsUnknown() {
		return false
	}
	return a.ValueInt64() != b.ValueInt64()
}

var (
	_ resource.Resource                = &kubernetesResource{}
	_ resource.ResourceWithImportState = &kubernetesResource{}
)
