package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// attachTimeout — sunucunun running, volume'ün hazır olmasını bekleme süresi (yeni açılan kaynaklar için).
const attachTimeout = 10 * time.Minute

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
	repStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Attaches a **block volume** to a server (live, same region). Destroying it detaches the volume; the data is kept. Changing either side detaches and re-attaches. A freshly created server or volume is waited for (up to 10 minutes) until it can be attached.",
		Attributes: map[string]schema.Attribute{
			"id":        schema.StringAttribute{Computed: true, MarkdownDescription: "Same as `volume_id` (a volume is attached to at most one server).", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"volume_id": schema.StringAttribute{Required: true, MarkdownDescription: "Volume ID (`tres_volume.id`). Changing it **forces a new attachment**.", PlanModifiers: repStr},
			"server_id": schema.StringAttribute{Required: true, MarkdownDescription: "Server ID (`tres_server.id`) in the volume's region. Changing it **forces a new attachment**.", PlanModifiers: repStr},
			"device":    schema.StringAttribute{Computed: true, MarkdownDescription: "Guest device path (e.g. `/dev/vdb`). Mount by filesystem UUID or label rather than this path.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		},
	}
}

func (r *volumeAttachmentResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *volumeAttachmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan volumeAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	volumeID, serverID := plan.VolumeID.ValueString(), plan.ServerID.ValueString()

	// Yeni açılan sunucu henüz provisioning olabilir; bağlama çalışan sunucu ister.
	if err := waitForServerRunning(ctx, r.client, serverID, attachTimeout); err != nil {
		resp.Diagnostics.AddError("Server is not ready for a volume", err.Error())
		return
	}
	if err := waitForVolumeReady(ctx, r.client, volumeID, attachTimeout); err != nil {
		resp.Diagnostics.AddError("Volume is not ready to attach", err.Error())
		return
	}

	var out volumeEnvelope
	if err := r.client.Post("/volumes/"+volumeID+"/actions/attach", map[string]any{"server": serverID}, &out); err != nil {
		resp.Diagnostics.AddError("Volume could not be attached", err.Error())
		return
	}
	if out.Volume.ID == "" {
		if err := r.client.Get("/volumes/"+volumeID, &out); err != nil {
			resp.Diagnostics.AddError("Volume could not be read after attach", err.Error())
			return
		}
	}
	plan.ID = types.StringValue(volumeID)
	plan.Device = types.StringValue(out.Volume.Device)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *volumeAttachmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state volumeAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	volumeID := state.VolumeID.ValueString()
	if volumeID == "" {
		volumeID = state.ID.ValueString() // import: yalnız id gelir
	}

	var out volumeEnvelope
	if err := r.client.Get("/volumes/"+volumeID, &out); err != nil {
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Volume could not be read", err.Error())
		return
	}
	// Volume ayrılmış ya da başka sunucuya bağlanmışsa bu bağlantı artık yok (drift → yeniden oluşturulur).
	if out.Volume.AttachedTo == "" || (!state.ServerID.IsNull() && state.ServerID.ValueString() != "" && out.Volume.AttachedTo != state.ServerID.ValueString()) {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(volumeID)
	state.VolumeID = types.StringValue(volumeID)
	state.ServerID = types.StringValue(out.Volume.AttachedTo)
	state.Device = types.StringValue(out.Volume.Device)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update — iki argüman da RequiresReplace; çağrılmaz.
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
	volumeID := state.VolumeID.ValueString()

	var out volumeEnvelope
	if err := r.client.Get("/volumes/"+volumeID, &out); err != nil {
		if IsNotFound(err) {
			return // volume zaten silinmiş
		}
		resp.Diagnostics.AddError("Volume could not be read", err.Error())
		return
	}
	if out.Volume.AttachedTo == "" || out.Volume.AttachedTo != state.ServerID.ValueString() {
		return // zaten ayrılmış ya da başka sunucuya bağlı — o bağlantı bu kaynağın değil
	}
	if err := r.client.Post("/volumes/"+volumeID+"/actions/detach", map[string]any{}, nil); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Volume could not be detached", err.Error())
	}
}

func (r *volumeAttachmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("volume_id"), req.ID)...)
}

// waitForVolumeReady — yeni volume `creating` durumundan çıkana kadar bekler.
func waitForVolumeReady(ctx context.Context, c *Client, id string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var out volumeEnvelope
		if err := c.Get("/volumes/"+id, &out); err != nil {
			return err
		}
		switch out.Volume.Status {
		case "creating", "pending", "resizing":
		default:
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("volume %s is %q after %s", id, out.Volume.Status, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.PollInterval):
		}
	}
}

var (
	_ resource.Resource                = &volumeAttachmentResource{}
	_ resource.ResourceWithImportState = &volumeAttachmentResource{}
)
