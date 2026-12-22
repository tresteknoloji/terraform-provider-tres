package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// How long attach / detach wait for the volume (and the server) to settle.
var (
	volumeAttachTimeout = 15 * time.Minute
	volumeDetachTimeout = 10 * time.Minute
)

type volumeAttachmentResource struct{ client *Client }

func NewVolumeAttachmentResource() resource.Resource { return &volumeAttachmentResource{} }

type volumeAttachmentModel struct {
	ID       types.String `tfsdk:"id"`
	VolumeID types.String `tfsdk:"volume_id"`
	ServerID types.String `tfsdk:"server_id"`
	Device   types.String `tfsdk:"device"`
}

func (r *volumeAttachmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume_attachment"
}

func (r *volumeAttachmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repl := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Attaches a `tres_volume` to a `tres_server` (hot-plug — no reboot). The volume and the server must be in the same region; the server must be running. `apply` waits until the volume is attached; `destroy` detaches it (the data stays on the volume) and waits until it is free again. Changing `volume_id` or `server_id` moves the volume (detach + attach).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<volume_id>/<server_id>`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"volume_id": schema.StringAttribute{Required: true, MarkdownDescription: "ID of the `tres_volume`.", PlanModifiers: repl},
			"server_id": schema.StringAttribute{Required: true, MarkdownDescription: "ID of the `tres_server`.", PlanModifiers: repl},
			"device": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Device path inside the server (e.g. `/dev/vdb`).",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *volumeAttachmentResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *volumeAttachmentResource) getVolume(ctx context.Context, id string) (volumeAPI, error) {
	var out volumeEnvelope
	err := r.client.Get(ctx, "/volumes/"+id, &out)
	return out.Volume, err
}

func (r *volumeAttachmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan volumeAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	volID, srvID := plan.VolumeID.ValueString(), plan.ServerID.ValueString()
	deadline := time.Now().Add(volumeAttachTimeout)

	// 1) The volume must be free (a new volume is "creating" for a moment). Already attached here = done.
	alreadyAttached := false
	err := waitFor(ctx, time.Until(deadline), "the volume to become available", func() (bool, string, error) {
		v, err := r.getVolume(ctx, volID)
		if err != nil {
			return false, "", err
		}
		switch {
		case v.AttachedTo == srvID && (v.Status == "attached" || v.Status == "attaching"):
			alreadyAttached = true
			return true, v.Status, nil
		case v.Status == "available":
			return true, v.Status, nil
		case v.Status == "creating" || v.Status == "detaching":
			return false, v.Status, nil
		case v.AttachedTo != "":
			return false, v.Status, fmt.Errorf("the volume is attached to another server (%s) — detach it there first", v.AttachedTo)
		default:
			return false, v.Status, fmt.Errorf("the volume cannot be attached while it is %q", v.Status)
		}
	})
	if err != nil {
		resp.Diagnostics.AddError("Volume could not be attached", err.Error())
		return
	}

	if !alreadyAttached {
		// 2) Volumes attach to running servers only (a new server is "provisioning" for a few minutes).
		err = waitFor(ctx, time.Until(deadline), "the server to be running", func() (bool, string, error) {
			var out serverEnvelope
			if err := r.client.Get(ctx, "/servers/"+srvID, &out); err != nil {
				return false, "", err
			}
			switch out.Server.Status {
			case "running":
				return true, out.Server.Status, nil
			case "provisioning", "starting", "migrating", "rebooting":
				return false, out.Server.Status, nil
			default:
				return false, out.Server.Status, fmt.Errorf("volumes can only be attached to a running server (the server is %q)", out.Server.Status)
			}
		})
		if err != nil {
			resp.Diagnostics.AddError("Volume could not be attached", err.Error())
			return
		}

		// 3) Attach.
		if err := r.client.Post(ctx, "/volumes/"+volID+"/actions/attach", map[string]any{"server": srvID}, nil); err != nil {
			resp.Diagnostics.AddError("Volume could not be attached", err.Error())
			return
		}
	}

	// Track the attachment before waiting: if the wait fails, Terraform still knows to detach it.
	plan.ID = types.StringValue(joinID(volID, srvID))
	plan.Device = types.StringValue("")
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// 4) Wait for the hot-plug to finish.
	var device string
	err = waitFor(ctx, time.Until(deadline), "the volume to be attached", func() (bool, string, error) {
		v, err := r.getVolume(ctx, volID)
		if err != nil {
			return false, "", err
		}
		switch {
		case v.Status == "attached" && v.AttachedTo == srvID:
			device = v.Device
			return true, v.Status, nil
		case v.Status == "attaching":
			return false, v.Status, nil
		default:
			return false, v.Status, fmt.Errorf("the attachment failed (volume status %q)", v.Status)
		}
	})
	if err != nil {
		resp.Diagnostics.AddError("Volume could not be attached", err.Error())
		return
	}
	plan.Device = types.StringValue(device)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *volumeAttachmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state volumeAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.getVolume(ctx, state.VolumeID.ValueString())
	if err != nil {
		handleReadError(ctx, resp, err, "Volume attachment")
		return
	}
	// Detached (or moved to another server) outside Terraform → gone; the next plan re-attaches it.
	if v.AttachedTo != state.ServerID.ValueString() || (v.Status != "attached" && v.Status != "attaching") {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(joinID(state.VolumeID.ValueString(), state.ServerID.ValueString()))
	state.Device = types.StringValue(v.Device)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update — both arguments force a replacement; nothing is updated in place.
func (r *volumeAttachmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan volumeAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *volumeAttachmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state volumeAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	volID, srvID := state.VolumeID.ValueString(), state.ServerID.ValueString()
	deadline := time.Now().Add(volumeDetachTimeout)

	// A hot-plug still in progress has to finish before the volume can be detached.
	detach := false
	err := waitFor(ctx, time.Until(deadline), "the volume to settle", func() (bool, string, error) {
		v, err := r.getVolume(ctx, volID)
		if IsNotFound(err) {
			return true, "", nil // the volume is gone
		}
		if err != nil {
			return false, "", err
		}
		if v.AttachedTo != srvID {
			return true, v.Status, nil // not attached to this server (any more)
		}
		switch v.Status {
		case "attached":
			detach = true
			return true, v.Status, nil
		case "attaching":
			return false, v.Status, nil
		default: // detaching / available / error
			return true, v.Status, nil
		}
	})
	if err != nil {
		resp.Diagnostics.AddError("Volume could not be detached", err.Error())
		return
	}

	if detach {
		if err := r.client.Post(ctx, "/volumes/"+volID+"/actions/detach", nil, nil); err != nil && !IsNotFound(err) && ErrorCode(err) != "not_attached" {
			resp.Diagnostics.AddError("Volume could not be detached", err.Error())
			return
		}
	}

	// Wait until the volume is free — the server (or the volume) can only be deleted after that.
	err = waitFor(ctx, time.Until(deadline), "the volume to be detached", func() (bool, string, error) {
		v, err := r.getVolume(ctx, volID)
		if IsNotFound(err) {
			return true, "", nil
		}
		if err != nil {
			return false, "", err
		}
		if v.AttachedTo != srvID && v.Status != "detaching" {
			return true, v.Status, nil
		}
		switch v.Status {
		case "available", "terminated":
			return true, v.Status, nil
		case "detaching", "attached":
			return false, v.Status, nil
		default:
			return false, v.Status, fmt.Errorf("the detach failed (volume status %q)", v.Status)
		}
	})
	if err != nil {
		resp.Diagnostics.AddError("Volume could not be detached", err.Error())
	}
}

func (r *volumeAttachmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	volID, srvID := req.ID, ""
	if strings.Contains(req.ID, "/") {
		parts, err := splitID(req.ID, 2, "<volume_id>/<server_id> or <volume_id>")
		if err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
		volID, srvID = parts[0], parts[1]
	} else {
		v, err := r.getVolume(ctx, volID)
		if err != nil {
			resp.Diagnostics.AddError("Volume could not be read", err.Error())
			return
		}
		if v.AttachedTo == "" {
			resp.Diagnostics.AddError("Volume is not attached", "Volume "+volID+" is not attached to a server — there is no attachment to import.")
			return
		}
		srvID = v.AttachedTo
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), joinID(volID, srvID))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("volume_id"), volID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("server_id"), srvID)...)
}

var (
	_ resource.Resource                = &volumeAttachmentResource{}
	_ resource.ResourceWithImportState = &volumeAttachmentResource{}
)
