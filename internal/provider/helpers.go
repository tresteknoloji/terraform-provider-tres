package provider

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ---------------------------------------------------------------------------------------------
// Read / Delete error handling
// ---------------------------------------------------------------------------------------------

// handleReadError — a 404 means the object was deleted outside Terraform: drop it from state so the
// next plan recreates it. Anything else (network error, 5xx, 401/403, rate limit) is reported and the
// state is KEPT — dropping it would make Terraform plan a duplicate of a live object.
func handleReadError(ctx context.Context, resp *resource.ReadResponse, err error, what string) {
	if IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.AddError(what+" could not be read", err.Error())
}

// ignoreNotFound — for Delete: an object that is already gone is the desired end state.
func ignoreNotFound(err error) error {
	if IsNotFound(err) {
		return nil
	}
	return err
}

// ---------------------------------------------------------------------------------------------
// Import adoption
// ---------------------------------------------------------------------------------------------

// privateImportedKey — set in private state by ImportState and cleared by the first Update. While it is
// set, a create-only argument whose prior value is null (the API cannot report it, e.g. a password or the
// image slug) is adopted from configuration instead of forcing the live object to be recreated.
const privateImportedKey = "imported"

type privateData interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateSetter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func markImported(ctx context.Context, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateImportedKey, []byte("true"))...)
}

func clearImported(ctx context.Context, p privateSetter) diag.Diagnostics {
	return p.SetKey(ctx, privateImportedKey, nil)
}

func isImported(ctx context.Context, p privateData) bool {
	if p == nil {
		return false
	}
	v, _ := p.GetKey(ctx, privateImportedKey)
	return string(v) == "true"
}

// importStateWithAdoption — passthrough import of the ID + the adoption marker.
func importStateWithAdoption(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, idPath path.Path) {
	resource.ImportStatePassthroughID(ctx, idPath, req, resp)
	markImported(ctx, resp)
}

// replaceUnlessImported decides like RequiresReplace, except that a null prior value right after an
// import is adopted from configuration (no replacement).
func replaceUnlessImported(ctx context.Context, stateRaw, planRaw bool, planValue, stateValue attr.Value, p privateData) bool {
	if stateRaw || planRaw { // create or destroy
		return false
	}
	if planValue.Equal(stateValue) {
		return false
	}
	if stateValue.IsNull() && isImported(ctx, p) {
		return false
	}
	return true
}

const replaceUnlessImportedDesc = "Changing this value forces a new resource. Right after `terraform import`, a value the API cannot report is adopted from configuration instead."

type replaceUnlessImportedString struct{}

func (replaceUnlessImportedString) Description(context.Context) string {
	return replaceUnlessImportedDesc
}
func (replaceUnlessImportedString) MarkdownDescription(context.Context) string {
	return replaceUnlessImportedDesc
}
func (replaceUnlessImportedString) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	resp.RequiresReplace = replaceUnlessImported(ctx, req.State.Raw.IsNull(), req.Plan.Raw.IsNull(), req.PlanValue, req.StateValue, req.Private)
}

type replaceUnlessImportedBool struct{}

func (replaceUnlessImportedBool) Description(context.Context) string {
	return replaceUnlessImportedDesc
}
func (replaceUnlessImportedBool) MarkdownDescription(context.Context) string {
	return replaceUnlessImportedDesc
}
func (replaceUnlessImportedBool) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	resp.RequiresReplace = replaceUnlessImported(ctx, req.State.Raw.IsNull(), req.Plan.Raw.IsNull(), req.PlanValue, req.StateValue, req.Private)
}

type replaceUnlessImportedInt64 struct{}

func (replaceUnlessImportedInt64) Description(context.Context) string {
	return replaceUnlessImportedDesc
}
func (replaceUnlessImportedInt64) MarkdownDescription(context.Context) string {
	return replaceUnlessImportedDesc
}
func (replaceUnlessImportedInt64) PlanModifyInt64(ctx context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	resp.RequiresReplace = replaceUnlessImported(ctx, req.State.Raw.IsNull(), req.Plan.Raw.IsNull(), req.PlanValue, req.StateValue, req.Private)
}

type replaceUnlessImportedList struct{}

func (replaceUnlessImportedList) Description(context.Context) string {
	return replaceUnlessImportedDesc
}
func (replaceUnlessImportedList) MarkdownDescription(context.Context) string {
	return replaceUnlessImportedDesc
}
func (replaceUnlessImportedList) PlanModifyList(ctx context.Context, req planmodifier.ListRequest, resp *planmodifier.ListResponse) {
	resp.RequiresReplace = replaceUnlessImported(ctx, req.State.Raw.IsNull(), req.Plan.Raw.IsNull(), req.PlanValue, req.StateValue, req.Private)
}

// ---------------------------------------------------------------------------------------------
// project_id — Optional + Computed
// ---------------------------------------------------------------------------------------------

// projectIDKeepState — when project_id is not configured, keep the prior value (also a null one: an API
// that does not report the project must not cause a "(known after apply)" diff on every plan).
type projectIDKeepState struct{}

func (projectIDKeepState) Description(context.Context) string {
	return "Keeps the current project when project_id is not configured."
}
func (projectIDKeepState) MarkdownDescription(ctx context.Context) string {
	return projectIDKeepState{}.Description(ctx)
}
func (projectIDKeepState) PlanModifyInt64(_ context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() { // create / destroy
		return
	}
	if !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() {
		return
	}
	resp.PlanValue = req.StateValue
}

// projectIDReplace — a resource cannot move between projects: a configured project_id that differs from
// the project the API reports forces a new resource. A null prior value (older provider state, or an API
// that does not report the project) is adopted instead of recreating a live object.
type projectIDReplace struct{}

func (projectIDReplace) Description(context.Context) string {
	return "Changing the configured project forces a new resource."
}
func (projectIDReplace) MarkdownDescription(ctx context.Context) string {
	return projectIDReplace{}.Description(ctx)
}
func (projectIDReplace) PlanModifyInt64(_ context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	if req.StateValue.IsNull() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	resp.RequiresReplace = true
}

func projectIDModifiers() []planmodifier.Int64 {
	return []planmodifier.Int64{projectIDKeepState{}, projectIDReplace{}}
}

const projectIDDescription = "Project ID (integer — see the `tres_project` data source to look one up by name or by the uuid shown in the panel). Defaults to the account's default project; the project actually used is always reported here. A resource cannot be moved between projects: changing a configured value forces a new resource."

// setProjectID — writes the API value, but never replaces a known value with null (older API versions
// did not report the project; the configured / previous value stays authoritative then).
func setProjectID(dst *types.Int64, api *int64) {
	if api != nil {
		*dst = types.Int64Value(*api)
		return
	}
	if dst.IsUnknown() {
		*dst = types.Int64Null()
	}
}

// ---------------------------------------------------------------------------------------------
// Polling
// ---------------------------------------------------------------------------------------------

// pollInterval — delay between status polls (tests shorten it). Kept modest: the API is rate limited.
var pollInterval = 10 * time.Second

// waitFor — calls check until it reports done, returns an error, the timeout elapses or ctx is cancelled.
// check returns (done, current-status-for-messages, error).
func waitFor(ctx context.Context, timeout time.Duration, what string, check func() (bool, string, error)) error {
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		done, status, err := check()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if status != "" {
			last = status
		}
		if time.Now().After(deadline) {
			if last != "" {
				return fmt.Errorf("timed out after %s waiting for %s (last status: %s)", timeout, what, last)
			}
			return fmt.Errorf("timed out after %s waiting for %s", timeout, what)
		}
		if err := sleepCtx(ctx, pollInterval); err != nil {
			return fmt.Errorf("stopped waiting for %s: %w", what, err)
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Locations
// ---------------------------------------------------------------------------------------------

type locationAPI struct {
	RegionID  int64  `json:"region_id"`
	Slug      string `json:"slug"`
	Label     string `json:"label"`
	Name      string `json:"name"`
	Available *bool  `json:"available"`
}

type locationsResp struct {
	Locations []locationAPI `json:"locations"`
}

// matchLocation — a region by slug / label / name / numeric id (case-insensitive), the same way the API
// resolves `location`.
func matchLocation(all []locationAPI, input string) (locationAPI, bool) {
	needle := foldName(input)
	for _, l := range all {
		cands := []string{l.Slug, l.Label, l.Name}
		if l.RegionID != 0 {
			cands = append(cands, strconv.FormatInt(l.RegionID, 10))
		}
		for _, cand := range cands {
			if cand != "" && foldName(cand) == needle {
				return l, true
			}
		}
	}
	return locationAPI{}, false
}

// foldName — case-insensitive form of a region name that also folds the Turkish dotted / dotless I
// ("İstanbul", "Istanbul" and "istanbul" are the same).
func foldName(s string) string {
	return strings.ToLower(strings.NewReplacer("İ", "i", "I", "i", "ı", "i").Replace(strings.TrimSpace(s)))
}

// resolveLocation — region id + label for a create request.
func resolveLocation(ctx context.Context, c *Client, input string) (int64, string, error) {
	var out locationsResp
	if err := c.Get(ctx, "/locations", &out); err != nil {
		return 0, "", fmt.Errorf("could not list locations: %w", err)
	}
	l, ok := matchLocation(out.Locations, input)
	if !ok {
		names := make([]string, 0, len(out.Locations))
		for _, l := range out.Locations {
			if l.Slug != "" {
				names = append(names, l.Slug)
			}
		}
		sort.Strings(names)
		return 0, "", fmt.Errorf("unknown location %q (available: %s)", input, strings.Join(names, ", "))
	}
	if l.Available != nil && !*l.Available {
		return 0, "", fmt.Errorf("location %q is not available for new resources", input)
	}
	label := l.Label
	if label == "" {
		label = l.Name
	}
	return l.RegionID, label, nil
}

// sameLocation — whether two spellings (slug / label / name / id) name the same region.
func sameLocation(ctx context.Context, c *Client, a, b string) (bool, error) {
	if foldName(a) == foldName(b) {
		return true, nil
	}
	var out locationsResp
	if err := c.Get(ctx, "/locations", &out); err != nil {
		return false, err
	}
	la, okA := matchLocation(out.Locations, a)
	lb, okB := matchLocation(out.Locations, b)
	return okA && okB && la.RegionID == lb.RegionID, nil
}

// planLocationReplace — for ModifyPlan: moving to another region forces a new resource; another spelling
// of the same region (slug ↔ name ↔ label) is updated in place. The planned location is compared with
// the configured one and with the region the API reports. Right after an import (the state holds the
// reported region) a location that cannot be resolved is adopted rather than replaced.
func planLocationReplace(ctx context.Context, c *Client, attr string, plan, state, region types.String, p privateData, resp *resource.ModifyPlanResponse) {
	if plan.Equal(state) || state.IsNull() {
		return // unchanged, or create
	}
	if known(plan) && c != nil {
		for _, ref := range []types.String{state, region} {
			if !known(ref) || ref.ValueString() == "" {
				continue
			}
			same, err := sameLocation(ctx, c, plan.ValueString(), ref.ValueString())
			if err != nil {
				resp.Diagnostics.AddAttributeError(path.Root(attr), "Location could not be checked",
					"Could not list the locations to compare "+strconv.Quote(plan.ValueString())+" with the current region: "+err.Error())
				return
			}
			if same {
				return
			}
		}
		if isImported(ctx, p) && !locationKnown(ctx, c, state.ValueString()) {
			return
		}
	}
	resp.RequiresReplace = append(resp.RequiresReplace, path.Root(attr))
}

// locationKnown — whether the value names one of the listed regions.
func locationKnown(ctx context.Context, c *Client, v string) bool {
	var out locationsResp
	if err := c.Get(ctx, "/locations", &out); err != nil {
		return false
	}
	_, ok := matchLocation(out.Locations, v)
	return ok
}

// ---------------------------------------------------------------------------------------------
// Composite IDs ("<parent>/<child>")
// ---------------------------------------------------------------------------------------------

func joinID(parts ...string) string { return strings.Join(parts, "/") }

func splitID(id string, n int, format string) ([]string, error) {
	parts := strings.Split(id, "/")
	if len(parts) != n {
		return nil, fmt.Errorf("unexpected ID %q, expected %s", id, format)
	}
	for _, p := range parts {
		if strings.TrimSpace(p) == "" {
			return nil, fmt.Errorf("unexpected ID %q, expected %s", id, format)
		}
	}
	return parts, nil
}

// ---------------------------------------------------------------------------------------------
// Small value helpers
// ---------------------------------------------------------------------------------------------

func stringOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func int64PtrValue(v *int64) types.Int64 {
	if v == nil {
		return types.Int64Null()
	}
	return types.Int64Value(*v)
}

func known(v attr.Value) bool { return !v.IsNull() && !v.IsUnknown() }

// stringListValue — a list of strings; an empty list (not null) when there are none.
func stringListValue(items []string) (types.List, diag.Diagnostics) {
	elems := make([]attr.Value, 0, len(items))
	for _, s := range items {
		elems = append(elems, types.StringValue(s))
	}
	return types.ListValue(types.StringType, elems)
}

// refIDValue — a reference to another object (e.g. firewall_id) as the API reports it: null when it
// reports none; the current (configured / prior) spelling when it names the same uuid, since the API
// answers in lower case and uuids are case-insensitive.
func refIDValue(current types.String, api *string) types.String {
	if api == nil || *api == "" {
		return types.StringNull()
	}
	if known(current) && strings.EqualFold(current.ValueString(), *api) {
		return current
	}
	return types.StringValue(*api)
}

// refIDBody — the JSON value that sets a reference in an update: the ID, or an explicit null that
// removes it for null / "" (leaving the field out of the body means "unchanged").
func refIDBody(v types.String) any {
	if v.IsNull() || v.ValueString() == "" {
		return nil
	}
	return v.ValueString()
}

// firewallIDValue — firewall_id of a server / load balancer in the state: the applied firewall's uuid
// (in the current spelling when it is the same uuid), or "" when none is applied. "" is also what the
// configuration uses to remove a firewall, so a removed firewall stays without a diff — and the state
// is never null, so UseStateForUnknown keeps it known on every update.
func firewallIDValue(current types.String, api *string) types.String {
	if api == nil || *api == "" {
		return types.StringValue("")
	}
	return refIDValue(current, api)
}

// firewallIDAfterUpdate — firewall_id after an in-place update. Left out of the configuration, the
// firewall is not managed by Terraform: keep the planned (prior) value even if it was changed outside
// Terraform in the meantime (e.g. between a saved plan and its apply) — the next refresh reports it —
// instead of failing with an inconsistent result.
func firewallIDAfterUpdate(cfg, planned, fromAPI types.String) types.String {
	if cfg.IsNull() && known(planned) {
		return planned
	}
	return fromAPI
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}
