package provider

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// tres_server.user_data — cloud-init that runs once, when the server is created. The API checks it the
// same way as validateUserData (422 validation_failed, errors.user_data), never stores it and never
// returns it: the value lives in the Terraform state only.

// userDataMaxBytes — the largest user data the API accepts (256 KB).
const userDataMaxBytes = 262144

// userDataBlank — the characters the API trims ("" or only these = no user data).
const userDataBlank = " \t\n\r\x00\x0b"

// userDataUnsupported — cloud-init formats the API rejects, by their first line (lower case).
var userDataUnsupported = []struct{ prefix, name string }{
	{"#include", "#include (a list of URLs)"},
	{"#cloud-boothook", "#cloud-boothook"},
	{"#part-handler", "#part-handler"},
	{"#cloud-config-archive", "#cloud-config-archive"},
	{"#cloud-config-jsonp", "#cloud-config-jsonp"},
	{"#upstart-job", "#upstart-job"},
	{"## template:", "a Jinja template (## template: jinja)"},
	{"content-type:", "a ready-made MIME multipart document"},
}

// normalizeUserData — the text as the API reads it: CRLF / CR line endings as LF, no leading BOM.
func normalizeUserData(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimPrefix(s, "\ufeff")
}

// userDataContent — what the server actually receives: normalized, without surrounding blank space.
func userDataContent(s string) string {
	return strings.Trim(normalizeUserData(s), userDataBlank)
}

// userDataSet — whether the value is sent to the API: known and not blank ("" = not set).
func userDataSet(v types.String) bool {
	return known(v) && userDataContent(v.ValueString()) != ""
}

// userDataReplaces — whether a planned change of user_data recreates the server. Only a set value that is
// replaced by another (or an unknown) one does. Removing it leaves the server as it is; a value added to
// a server that has none in the state (imported, created by an older provider version or added later)
// is only recorded, because cloud-init runs at creation only. Line endings, a leading BOM and blank space
// around the text are not a change — the server would receive the same user data.
func userDataReplaces(prior, planned types.String) bool {
	if !userDataSet(prior) {
		return false
	}
	if planned.IsUnknown() {
		return true
	}
	if !userDataSet(planned) {
		return false
	}
	return userDataContent(prior.ValueString()) != userDataContent(planned.ValueString())
}

const userDataReplaceDesc = "Changing a set value forces a new server. Removing it, or adding it to a server that has none in the state (e.g. right after `terraform import`), is only recorded."

// userDataReplace — the plan modifier of tres_server.user_data (see userDataReplaces).
type userDataReplace struct{}

func (userDataReplace) Description(context.Context) string {
	return userDataReplaceDesc
}
func (userDataReplace) MarkdownDescription(context.Context) string {
	return userDataReplaceDesc
}
func (userDataReplace) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return // create or destroy
	}
	resp.RequiresReplace = userDataReplaces(req.StateValue, req.PlanValue)
}

// validateUserData — the API's checks, so that invalid user data fails at plan time (before a replacement
// destroys the current server). Returns "" when the value is valid or blank.
func validateUserData(raw string) string {
	s := normalizeUserData(raw)
	if strings.Trim(s, userDataBlank) == "" {
		return "" // blank: not sent
	}
	if len(s) > userDataMaxBytes {
		return fmt.Sprintf("user_data is %d bytes; at most %d bytes (256 KB) are accepted.", len(s), userDataMaxBytes)
	}
	body := strings.TrimLeft(s, userDataBlank)
	first := strings.ToLower(strings.SplitN(body, "\n", 2)[0])
	if strings.HasPrefix(first, "#!") {
		return "" // a script: cloud-init runs it as root at the first boot; its content is not checked
	}
	for _, u := range userDataUnsupported {
		if strings.HasPrefix(first, u.prefix) {
			return fmt.Sprintf("This user_data format is not supported: %s. Use a #cloud-config document (YAML) or a script that starts with #!.", u.name)
		}
	}
	// base64 (e.g. base64encode in Terraform): cloud-init expects plain text and would skip it without a word.
	if !strings.HasPrefix(body, "#") && looksBase64UserData(body) {
		return "user_data looks base64-encoded. Pass the content as plain text (without base64encode)."
	}
	// A document without the #cloud-config header is read as YAML, so its first meaningful line must be a
	// "key:" — otherwise (e.g. a script whose #! line was forgotten) cloud-init does not recognise it and does nothing.
	if !strings.HasPrefix(first, "#cloud-config") && !userDataYAMLKey.MatchString(firstMeaningfulLine(body)) {
		return "user_data was not recognised: the first line must be #cloud-config (YAML) or a script that starts with #! (e.g. #!/bin/bash)."
	}
	// A #cloud-config document (with or without the header line): YAML is indented with spaces only — a line
	// that starts with a tab makes cloud-init skip the whole document. Line numbers count from the top.
	offset := strings.Count(s[:len(s)-len(body)], "\n")
	for i, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "\t") && strings.Trim(line, userDataBlank) != "" {
			return fmt.Sprintf("Line %d of user_data starts with a tab. YAML (#cloud-config) is indented with spaces only — cloud-init would skip the document.", offset+i+1)
		}
	}
	return ""
}

var (
	userDataBase64Chars = regexp.MustCompile(`\A[A-Za-z0-9+/=\s]+\z`)
	userDataYAMLKey     = regexp.MustCompile(`\A["']?[A-Za-z_][\w-]*["']?\s*:`)
)

// looksBase64UserData — whether the text is base64 of a cloud-init document or script (or of gzip data).
func looksBase64UserData(body string) bool {
	if !userDataBase64Chars.MatchString(body) {
		return false
	}
	dec, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(body), ""))
	if err != nil {
		return false
	}
	d := string(dec)
	return strings.HasPrefix(strings.TrimLeft(d, userDataBlank), "#") || strings.HasPrefix(d, "\x1f\x8b")
}

// firstMeaningfulLine — the first line that is not blank, a comment or a YAML document marker ("---").
func firstMeaningfulLine(body string) string {
	for _, l := range strings.Split(body, "\n") {
		t := strings.Trim(l, userDataBlank)
		if t == "" || strings.HasPrefix(t, "#") || t == "---" {
			continue
		}
		return t
	}
	return ""
}

// userDataValidator — validateUserData as a schema validator.
type userDataValidator struct{}

func (userDataValidator) Description(context.Context) string {
	return "a #cloud-config document or a script starting with #!, at most 256 KB, YAML indented with spaces"
}
func (v userDataValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (userDataValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !known(req.ConfigValue) {
		return
	}
	if msg := validateUserData(req.ConfigValue.ValueString()); msg != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid user_data", msg)
	}
}

// imageAPI — an operating system of GET /images (`value` is the slug a server is created with).
type imageAPI struct {
	Value            string `json:"value"`
	Slug             string `json:"slug"`
	Name             string `json:"name"`
	SupportsUserData *bool  `json:"supports_user_data"` // whether cloud-init user data runs (Linux images); absent in older API versions
}

type imagesResp struct {
	Images []imageAPI `json:"images"`
}

// imageSupportsUserData — whether the image (an OS slug) runs cloud-init user data. found=false when that
// is not known — the images cannot be listed, the image is not listed, or the API does not report it —
// and the API decides when the server is created.
func imageSupportsUserData(ctx context.Context, c *Client, image string) (supported, found bool) {
	var out imagesResp
	if err := c.Get(ctx, "/images", &out); err != nil {
		return false, false
	}
	image = strings.TrimSpace(image)
	for _, im := range out.Images {
		for _, cand := range []string{im.Value, im.Slug} {
			if cand != "" && strings.EqualFold(cand, image) {
				if im.SupportsUserData == nil {
					return false, false
				}
				return *im.SupportsUserData, true
			}
		}
	}
	return false, false
}

// userDataNotRunWarning — user_data added to a server that already exists is recorded without running.
func userDataNotRunWarning(server string) diag.Diagnostic {
	return diag.NewAttributeWarningDiagnostic(path.Root("user_data"), "user_data was not run on the existing server",
		fmt.Sprintf("user_data (cloud-init) only runs when a server is created, so it was recorded in the state without changing server %q. "+
			"If the server was created with this user data (e.g. it was imported), nothing needs to be done. "+
			"To run it, recreate the server with `terraform apply -replace=<address of this tres_server>` — "+
			"the server is destroyed and created again: its disk is wiped and its IP addresses may change.", server))
}
