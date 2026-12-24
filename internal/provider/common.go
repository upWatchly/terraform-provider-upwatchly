package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

type providerData struct {
	client    *client.Client
	workspace string
	// everyWorkspace is set for a key of the entire organization. The API refuses workspaceId from other keys.
	everyWorkspace bool
	operations     map[string]bool
}

// base holds what every resource needs.
type base struct {
	*providerData
	kind string // as in operation names, for example alert_recipient
	path string // collection, for example /v1/alert-recipients
}

func (b *base) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + b.kind
}

func (b *base) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", "This is a bug in the provider.")
		return
	}
	b.providerData = data
}

func (b *base) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !uuidPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID", "Use the UUID of the resource. You can copy it from the address of its page in Upwatchly.")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// permits reports a missing permission before anything is changed.
func (b *base) permits(diags *diag.Diagnostics, operations ...string) bool {
	var missing []string
	for _, operation := range operations {
		if !b.operations[operation] {
			missing = append(missing, operation)
		}
	}
	if len(missing) > 0 {
		diags.AddError("The API key does not allow this",
			"Missing operations: "+strings.Join(missing, ", ")+". Add them and their permissions to the key on the API keys page in Upwatchly. "+
				"Keys do not get operations that were added to Upwatchly later on their own.")
	}
	return len(missing) == 0
}

func (b *base) item(id types.String) string { return b.path + "/" + id.ValueString() }

func (b *base) setPaused(ctx context.Context, id types.String, paused bool) error {
	action := "/resume"
	if paused {
		action = "/pause"
	}
	return b.client.Act(ctx, b.item(id)+action)
}

func (b *base) pauseOperation(paused types.Bool, current bool) []string {
	switch {
	case paused.IsNull() || paused.IsUnknown() || paused.ValueBool() == current:
		return nil
	case current:
		return []string{"resume_" + b.kind}
	default:
		return []string{"pause_" + b.kind}
	}
}

// update pauses before other changes and resumes after them, because resuming checks the saved settings.
func (b *base) update(
	ctx context.Context, id types.String, private privateState, paused, current types.Bool, body map[string]any, diags *diag.Diagnostics,
) bool {
	change := b.pauseOperation(paused, current.ValueBool())
	if !b.permits(diags, append(change, "update_"+b.kind)...) {
		return false
	}
	pause := len(change) > 0 && paused.ValueBool()
	resume := len(change) > 0 && !pause
	if pause {
		if err := b.setPaused(ctx, id, true); err != nil {
			addError(diags, "Could not pause the "+b.kind, err)
			return false
		}
	}
	if len(body) > 0 {
		if err := b.client.Update(ctx, b.item(id), savedRevision(ctx, private), body); err != nil {
			addError(diags, "Could not update the "+b.kind, err)
			return false
		}
	}
	if resume {
		if err := b.setPaused(ctx, id, false); err != nil {
			addError(diags, "Could not resume the "+b.kind, err)
			return false
		}
	}
	return true
}

// remove deletes a resource. One that is already gone counts as deleted.
func (b *base) remove(ctx context.Context, id types.String, private privateState, diags *diag.Diagnostics) {
	if !b.permits(diags, "delete_"+b.kind) {
		return
	}
	err := b.client.Delete(ctx, b.item(id), savedRevision(ctx, private))
	if client.IsNotFound(err) {
		b.missing(ctx, private, diags)
		return
	}
	if err != nil {
		addError(diags, "Could not delete the "+b.kind, err)
	}
}

type privateState interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type writablePrivateState interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

const (
	workspaceKey = "workspace"
	revisionKey  = "revision"
)

// remember keeps the workspace for missing and the revision for the next change.
func (b *base) remember(ctx context.Context, private writablePrivateState, revision string, diags *diag.Diagnostics) {
	for key, value := range map[string]string{workspaceKey: b.workspace, revisionKey: revision} {
		data, err := json.Marshal(value)
		if err != nil {
			diags.AddError("Could not save the private state", err.Error())
			return
		}
		diags.Append(private.SetKey(ctx, key, data)...)
	}
}

// savedRevision may be empty or outdated. The client then reads the current one.
func savedRevision(ctx context.Context, private privateState) string {
	var revision string
	if data, diags := private.GetKey(ctx, revisionKey); !diags.HasError() && len(data) > 0 {
		_ = json.Unmarshal(data, &revision)
	}
	return revision
}

// missing tells whether a 404 means that the resource is gone. With a key for another
// workspace every resource answers 404, and dropping them all from the state would recreate them.
func (b *base) missing(ctx context.Context, private privateState, diags *diag.Diagnostics) bool {
	data, found := private.GetKey(ctx, workspaceKey)
	diags.Append(found...)
	var saved string
	if len(data) > 0 && json.Unmarshal(data, &saved) == nil && saved != "" && b.workspace != "" && saved != b.workspace {
		diags.AddError("The API key belongs to another workspace",
			"The "+b.kind+" was created in workspace "+saved+", but the provider now works with workspace "+b.workspace+
				". Use the previous API key, or remove the resource with terraform state rm.")
		return false
	}
	return !diags.HasError()
}

func addError(diags *diag.Diagnostics, summary string, err error) {
	hint := ""
	var failure *client.Error
	if errors.As(err, &failure) {
		switch failure.Status {
		case http.StatusBadRequest:
			hint = "Upwatchly rejected a value. Check the arguments of this resource."
		case http.StatusUnauthorized:
			hint = "The key is wrong, expired or revoked, or it is an MCP key. Use a Public API key."
		case http.StatusForbidden:
			hint = "Either the key lacks a permission, or the plan does not allow this value, such as a short interval or another region. " +
				"Request headers, a body and URLs with a query string need the permission \"Set headers, tokens and private URLs\"."
		case http.StatusNotFound:
			hint = "The resource or something it refers to does not exist in this workspace. Run terraform plan to refresh the state."
		case http.StatusConflict:
			hint = "The usual reasons are a region where Upwatchly has no servers now, a plan limit on the number of resources, " +
				"a domain that already exists in the organization (import it), " +
				"a domain that a monitor still uses, or a name shown on a published status page without its own display name."
		case http.StatusPreconditionFailed:
			hint = "Someone else keeps changing this resource. Try again."
		case http.StatusServiceUnavailable:
			hint = "The API is busy, or no location can run this type of check in the chosen regions."
		}
	}
	detail := err.Error()
	if hint != "" {
		detail += "\n\n" + hint
	}
	diags.AddError(summary, detail)
}

var (
	uuidPattern   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	uuidValidator = stringvalidator.RegexMatches(uuidPattern, "must be a lowercase UUID")
	trimmed       = stringvalidator.RegexMatches(regexp.MustCompile(`^\S(?s:.*\S)?$`), "must not start or end with a space")
)

func idAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Computed: true, MarkdownDescription: "UUID of the resource.",
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func nameAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Required: true, MarkdownDescription: "Name shown in Upwatchly.",
		Validators: []validator.String{stringvalidator.LengthBetween(1, 250), trimmed},
	}
}

func pausedAttribute() schema.BoolAttribute {
	return schema.BoolAttribute{
		Optional: true, Computed: true,
		MarkdownDescription: "Whether monitoring is paused. Leave it out to pause and resume in Upwatchly without Terraform undoing it.",
		PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
	}
}

func recipientsAttribute() schema.SetAttribute {
	return schema.SetAttribute{
		ElementType: types.StringType, Optional: true, Computed: true,
		MarkdownDescription: "IDs of the alert recipients. `[]` removes all of them. Leave it out to manage recipients in Upwatchly.",
		Validators:          []validator.Set{setvalidator.SizeAtMost(100), setvalidator.ValueStringsAre(uuidValidator)},
		PlanModifiers:       []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
	}
}

func known(value interface {
	IsNull() bool
	IsUnknown() bool
}) bool {
	return !value.IsNull() && !value.IsUnknown()
}

func stringSet(values []string) types.Set {
	elements := make([]string, len(values))
	copy(elements, values)
	set, _ := types.SetValueFrom(context.Background(), types.StringType, elements)
	return set
}

func setStrings(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	values := []string{}
	diags.Append(set.ElementsAs(ctx, &values, false)...)
	slices.Sort(values)
	return values
}

// putStrings adds a set to a request unless Terraform does not manage it.
func putStrings(ctx context.Context, body map[string]any, name string, set types.Set, diags *diag.Diagnostics) {
	if known(set) {
		body[name] = setStrings(ctx, set, diags)
	}
}

func putInt(body map[string]any, name string, value types.Int64) {
	if known(value) {
		body[name] = value.ValueInt64()
	}
}

func putBool(body map[string]any, name string, value types.Bool) {
	if known(value) {
		body[name] = value.ValueBool()
	}
}

func putString(body map[string]any, name string, value types.String) {
	if known(value) {
		body[name] = value.ValueString()
	}
}
