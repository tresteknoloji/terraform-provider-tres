package provider

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// networkAttachTimeout - how long Create waits for a new server to finish provisioning before it attaches it.
var networkAttachTimeout = 15 * time.Minute

// networkReadyTimeout - how long Create then waits for the attachment to be set up (status attaching → attached).
// API 1.18.0+ answers the attach request with "attaching" and sets the interface up in the background.
var networkReadyTimeout = 10 * time.Minute

type networkAttachmentResource struct{ client *Client }

func NewNetworkAttachmentResource() resource.Resource { return &networkAttachmentResource{} }

type networkAttachmentModel struct {
	ID        types.String `tfsdk:"id"`
	NetworkID types.String `tfsdk:"network_id"`
	ServerID  types.String `tfsdk:"server_id"`
	IP        types.String `tfsdk:"ip"`
	Status    types.String `tfsdk:"status"`
}

type networkAttachmentAPI struct {
	NetworkID string `json:"network_id"`
	ServerID  string `json:"server_id"`
	IP        string `json:"ip"`
	Status    string `json:"status"`
}

type networkAttachmentEnvelope struct {
	Attachment networkAttachmentAPI `json:"attachment"`
}

func (r *networkAttachmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_network_attachment"
}

func (r *networkAttachmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repl := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Attaches a `tres_server` to a private network (`tres_network`): the server gets a network interface with a private IPv4 address in the network's range - picked automatically, or the one you set in `ip`. A new server is attached as soon as it has finished provisioning, and `apply` then waits until the private interface is ready on the server (`status = \"attached\"`), so resources and provisioners that use the private address find it working. `destroy` detaches the server (the interface and its private address are removed). Every argument forces a new attachment: changing `network_id`, `server_id` or `ip` detaches and attaches again. A server can be attached to several networks - one `tres_network_attachment` per network.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<network_id>/<server_id>`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"network_id": schema.StringAttribute{Required: true, MarkdownDescription: "ID of the `tres_network`.", PlanModifiers: repl},
			"server_id":  schema.StringAttribute{Required: true, MarkdownDescription: "ID of the `tres_server`.", PlanModifiers: repl},
			"ip": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Private IPv4 address of the server in the network. It must be inside the network's `cidr`; leave it out to get a free address automatically (reported here). Changing it re-attaches the server with the new address.",
				PlanModifiers:       repl,
				Validators:          []validator.String{ipv4AddressValidator{}},
			},
			"status": schema.StringAttribute{Computed: true, MarkdownDescription: "Attachment status: `attached` once the private interface is ready on the server (creating the resource waits for this), `attaching` while it is being set up, `error` if it could not be set up (replace the resource to attach again: `terraform apply -replace=<address>`)."},
		},
	}
}

func (r *networkAttachmentResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

// attached - the server's entry in GET /networks/{id} (found=false when it is not attached).
func (r *networkAttachmentResource) attached(ctx context.Context, netID, srvID string) (networkServerAPI, bool, error) {
	var out networkEnvelope
	if err := r.client.Get(ctx, "/networks/"+netID, &out); err != nil {
		return networkServerAPI{}, false, err
	}
	for _, s := range out.Network.Servers {
		if strings.EqualFold(s.ServerID, srvID) {
			return s, true, nil
		}
	}
	return networkServerAPI{}, false, nil
}

func (r *networkAttachmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan networkAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	netID, srvID := plan.NetworkID.ValueString(), plan.ServerID.ValueString()
	body := map[string]any{"server_id": srvID}
	if known(plan.IP) {
		body["ip"] = plan.IP.ValueString()
	}

	// A new server is "provisioning" for a few minutes: attach once it has settled. The API also answers
	// 409 server_not_ready until the server exists on the platform - keep waiting then, too.
	var att networkAttachmentAPI
	err := waitFor(ctx, networkAttachTimeout, "the server to be ready for the network", func() (bool, string, error) {
		var s serverEnvelope
		if err := r.client.Get(ctx, "/servers/"+srvID, &s); err != nil {
			return false, "", err
		}
		switch s.Server.Status {
		case "provisioning", "starting", "stopping", "rebooting", "migrating":
			return false, s.Server.Status, nil
		case "error", "deleting", "terminated":
			return false, s.Server.Status, fmt.Errorf("the server cannot be attached while it is %q", s.Server.Status)
		}
		var out networkAttachmentEnvelope
		err := r.client.Post(ctx, "/networks/"+netID+"/actions/attach", body, &out)
		switch ErrorCode(err) {
		case "":
			if err != nil {
				return false, "", err
			}
			att = out.Attachment
			return true, att.Status, nil
		case "server_not_ready":
			return false, "server not ready", nil
		case "already_attached":
			// Attached before (e.g. in the panel, or by a create whose response was lost): adopt it unless
			// it has another address than the one configured.
			cur, found, gerr := r.attached(ctx, netID, srvID)
			if gerr != nil {
				return false, "", gerr
			}
			if !found {
				return false, "", err
			}
			if known(plan.IP) && cur.IP != "" && cur.IP != plan.IP.ValueString() {
				return false, "", fmt.Errorf("the server is already attached to this network with the private IP %s (requested %s) - detach it first, or set ip = %q", cur.IP, plan.IP.ValueString(), cur.IP)
			}
			att = networkAttachmentAPI{NetworkID: netID, ServerID: srvID, IP: cur.IP, Status: cur.Status}
			return true, cur.Status, nil
		default:
			return false, "", err
		}
	})
	if err != nil {
		resp.Diagnostics.AddError("Server could not be attached to the network", err.Error())
		return
	}

	// The platform sets the interface up in the background: wait until it is ready, so that whatever
	// depends on the private address (provisioners, other resources) finds it working.
	if att.Status != "" && att.Status != "attached" {
		werr := waitFor(ctx, networkReadyTimeout, "the private network interface to be ready", func() (bool, string, error) {
			cur, found, gerr := r.attached(ctx, netID, srvID)
			if gerr != nil {
				return false, "", gerr
			}
			if !found {
				return false, "", fmt.Errorf("the attachment disappeared while it was being set up")
			}
			if cur.IP != "" {
				att.IP = cur.IP
			}
			att.Status = cur.Status
			switch cur.Status {
			case "attached":
				return true, cur.Status, nil
			case "error":
				return false, cur.Status, fmt.Errorf("the private network interface could not be set up on the server")
			}
			return false, cur.Status, nil
		})
		if werr != nil {
			// Keep the attachment in the state (so it can be detached) and fail: Terraform marks the resource
			// tainted, and the next apply detaches and attaches it again.
			plan.ID = types.StringValue(joinID(netID, srvID))
			plan.Status = types.StringValue(att.Status)
			if !known(plan.IP) || att.IP != "" {
				plan.IP = stringOrNull(att.IP)
			}
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			resp.Diagnostics.AddError("Server could not be attached to the network", werr.Error()+". Apply again to detach and re-attach it.")
			return
		}
	}

	plan.ID = types.StringValue(joinID(netID, srvID))
	plan.Status = types.StringValue(att.Status)
	switch {
	case !known(plan.IP):
		plan.IP = stringOrNull(att.IP)
	case att.IP != "" && att.IP != plan.IP.ValueString():
		// Track the real attachment (so Terraform can detach it) and fail: the next apply re-attaches it.
		requested := plan.IP.ValueString()
		plan.IP = types.StringValue(att.IP)
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		resp.Diagnostics.AddError("Unexpected private IP", fmt.Sprintf("The server was attached with %s instead of the requested %s.", att.IP, requested))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *networkAttachmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state networkAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	netID, srvID := state.NetworkID.ValueString(), state.ServerID.ValueString()
	cur, found, err := r.attached(ctx, netID, srvID)
	if err != nil {
		handleReadError(ctx, resp, err, "Network attachment") // 404 = the network is gone
		return
	}
	// Detached outside Terraform (or the server is gone) → gone; the next plan attaches it again.
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(joinID(netID, srvID))
	state.IP = stringOrNull(cur.IP)
	state.Status = types.StringValue(cur.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update - every argument forces a replacement; nothing is updated in place.
func (r *networkAttachmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan networkAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *networkAttachmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state networkAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Post(ctx, "/networks/"+state.NetworkID.ValueString()+"/actions/detach", map[string]any{"server_id": state.ServerID.ValueString()}, nil)
	// 404: the network is gone, or the server is not attached any more (not_attached) - nothing to detach.
	if err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Server could not be detached from the network", err.Error())
	}
}

func (r *networkAttachmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "<network_id>/<server_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("network_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("server_id"), parts[1])...)
}

// ipv4AddressValidator - a single IPv4 address (private network addresses are IPv4).
type ipv4AddressValidator struct{}

func (ipv4AddressValidator) Description(context.Context) string {
	return "value must be a single IPv4 address"
}
func (v ipv4AddressValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (ipv4AddressValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !known(req.ConfigValue) {
		return
	}
	if ip := net.ParseIP(req.ConfigValue.ValueString()); ip == nil || ip.To4() == nil || strings.Contains(req.ConfigValue.ValueString(), ":") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid IPv4 address",
			fmt.Sprintf("%q is not a single IPv4 address (no CIDR, port or hostname), e.g. \"10.20.0.10\".", req.ConfigValue.ValueString()))
	}
}

var (
	_ resource.Resource                = &networkAttachmentResource{}
	_ resource.ResourceWithImportState = &networkAttachmentResource{}
)
