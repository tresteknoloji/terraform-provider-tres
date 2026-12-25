package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// tres_server.ip_source — where a new server's IP addresses come from (Tres API 1.15.0): "byoip", the
// API's default (the account's own IP block — BYOIP — first, not billed; the Tres pool, billed, when the
// account has no block or the block is full), or "shared" (always the Tres pool, billed). The API checks
// it (422 validation_failed, errors.ip_source), uses it at creation only and never returns it: the value
// lives in the Terraform state only.

const (
	ipSourceBYOIP  = "byoip"
	ipSourceShared = "shared"
)

// ipSourceSet — whether the value is sent to the API: known and not empty.
func ipSourceSet(v types.String) bool {
	return known(v) && v.ValueString() != ""
}

// ipSourceReplaces — whether a planned change of ip_source recreates the server. A server keeps the
// addresses it was created with, so only a set value that is replaced by another (or an unknown) one
// does. Removing it leaves the server as it is; a value added to a server that has none in the state
// (imported, created by an older provider version or added later) is only recorded.
func ipSourceReplaces(prior, planned types.String) bool {
	if !ipSourceSet(prior) {
		return false
	}
	if planned.IsUnknown() {
		return true
	}
	if !ipSourceSet(planned) {
		return false
	}
	return prior.ValueString() != planned.ValueString()
}

const ipSourceReplaceDesc = "Changing a set value forces a new server. Removing it, or adding it to a server that has none in the state (e.g. right after `terraform import`), is only recorded."

// ipSourceReplace — the plan modifier of tres_server.ip_source (see ipSourceReplaces).
type ipSourceReplace struct{}

func (ipSourceReplace) Description(context.Context) string {
	return ipSourceReplaceDesc
}
func (ipSourceReplace) MarkdownDescription(context.Context) string {
	return ipSourceReplaceDesc
}
func (ipSourceReplace) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return // create or destroy
	}
	resp.RequiresReplace = ipSourceReplaces(req.StateValue, req.PlanValue)
}

// ipSourceNotAppliedWarning — ip_source added to an existing server: recorded only, the addresses stay.
func ipSourceNotAppliedWarning(server string) diag.Diagnostic {
	return diag.NewAttributeWarningDiagnostic(path.Root("ip_source"), "ip_source was not applied to the existing server",
		fmt.Sprintf("ip_source only decides where the IP addresses of a new server come from, so it was recorded in the state without changing server %q — "+
			"its IP addresses stay as they are. If the server was created with this IP source (e.g. it was imported), nothing needs to be done. "+
			"To apply it, recreate the server with `terraform apply -replace=<address of this tres_server>` — "+
			"the server is destroyed and created again: its disk is wiped and it gets new IP addresses.", server))
}
