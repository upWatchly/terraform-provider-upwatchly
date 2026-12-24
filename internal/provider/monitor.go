package provider

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

type monitorResource struct{ base }

func newMonitorResource() resource.Resource {
	return &monitorResource{base{kind: "monitor", path: "/v1/monitors"}}
}

type assertionModel struct {
	Source          types.String `tfsdk:"source"`
	Operator        types.String `tfsdk:"operator"`
	Property        types.String `tfsdk:"property"`
	Value           types.String `tfsdk:"value"`
	CaseInsensitive types.Bool   `tfsdk:"case_insensitive"`
}

type httpModel struct {
	Method             types.String     `tfsdk:"method"`
	FollowRedirects    types.Bool       `tfsdk:"follow_redirects"`
	MaxRedirects       types.Int64      `tfsdk:"max_redirects"`
	DisableKeepAlives  types.Bool       `tfsdk:"disable_keep_alives"`
	Headers            types.Map        `tfsdk:"headers"`
	Body               types.String     `tfsdk:"body"`
	ExpectedStatusFrom types.Int64      `tfsdk:"expected_status_from"`
	ExpectedStatusTo   types.Int64      `tfsdk:"expected_status_to"`
	Assertions         []assertionModel `tfsdk:"assertions"`
	AssertionsLogic    types.String     `tfsdk:"assertions_logic"`
}

type tcpModel struct {
	Port            types.Int64      `tfsdk:"port"`
	TLS             types.Bool       `tfsdk:"tls"`
	Assertions      []assertionModel `tfsdk:"assertions"`
	AssertionsLogic types.String     `tfsdk:"assertions_logic"`
}

type pingModel struct{}

type notificationModel struct {
	Triggers           types.Set   `tfsdk:"triggers"`
	AlertDelaySeconds  types.Int64 `tfsdk:"alert_delay_seconds"`
	RepeatEveryMinutes types.Int64 `tfsdk:"repeat_every_minutes"`
	MaxRepeats         types.Int64 `tfsdk:"max_repeats"`
	GraceSeconds       types.Int64 `tfsdk:"confirmation_grace_seconds"`
	MinConfirmations   types.Int64 `tfsdk:"min_confirmations"`
	MinRegions         types.Int64 `tfsdk:"min_regions"`
}

type monitorModel struct {
	ID                types.String       `tfsdk:"id"`
	Name              types.String       `tfsdk:"name"`
	URL               types.String       `tfsdk:"url"`
	Regions           types.Set          `tfsdk:"regions"`
	IntervalSeconds   types.Int64        `tfsdk:"interval_seconds"`
	TimeoutSeconds    types.Int64        `tfsdk:"timeout_seconds"`
	AlertRecipientIDs types.Set          `tfsdk:"alert_recipient_ids"`
	LinkedDomainID    types.String       `tfsdk:"linked_domain_id"`
	Paused            types.Bool         `tfsdk:"paused"`
	HTTP              *httpModel         `tfsdk:"http"`
	TCP               *tcpModel          `tfsdk:"tcp"`
	Ping              *pingModel         `tfsdk:"ping"`
	Notification      *notificationModel `tfsdk:"notification"`
}

func (r *monitorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	// Another type of check needs a new monitor.
	typeChange := []planmodifier.Object{objectplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.ObjectRequest, resp *objectplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = req.StateValue.IsNull() != req.PlanValue.IsNull()
		}, "Changing the type of check creates a new monitor.", "Changing the type of check creates a new monitor.",
	)}
	flag := func(description string, value bool) schema.BoolAttribute {
		return schema.BoolAttribute{
			Optional: true, Computed: true, Default: booldefault.StaticBool(value),
			MarkdownDescription: fmt.Sprintf("%s `%t` by default.", description, value),
		}
	}
	number := func(description string, value int64, check validator.Int64) schema.Int64Attribute {
		return schema.Int64Attribute{
			Optional: true, Computed: true, Default: int64default.StaticInt64(value),
			MarkdownDescription: fmt.Sprintf("%s `%d` by default.", description, value), Validators: []validator.Int64{check},
		}
	}
	setting := func(description string, check validator.Int64) schema.Int64Attribute {
		return schema.Int64Attribute{
			Optional: true, MarkdownDescription: description, Validators: []validator.Int64{check},
		}
	}
	assertions := schema.ListNestedAttribute{
		Optional: true, MarkdownDescription: "Extra conditions for a successful check.",
		Validators: []validator.List{listvalidator.SizeBetween(1, 30)},
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"source": schema.StringAttribute{
				Required: true, MarkdownDescription: "`status_code`, `response_time`, `json_body`, `header` or `body_text`.",
				Validators: []validator.String{stringvalidator.OneOf("status_code", "response_time", "json_body", "header", "body_text")},
			},
			"operator": schema.StringAttribute{
				Required: true, MarkdownDescription: "`equals`, `not_equals`, `contains`, `not_contains`, `gt`, `lt`, `exists` or `not_exists`.",
				Validators: []validator.String{stringvalidator.OneOf("equals", "not_equals", "contains", "not_contains", "gt", "lt", "exists", "not_exists")},
			},
			"property": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Header name, or a path in the JSON body.", Validators: []validator.String{stringvalidator.LengthBetween(1, 4096)},
			},
			"value": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Expected value. Response time is in milliseconds.", Validators: []validator.String{stringvalidator.LengthAtMost(4096)},
			},
			"case_insensitive": flag("Ignore letter case.", false),
		}},
	}
	logic := schema.StringAttribute{
		Optional: true, Computed: true, Default: stringdefault.StaticString("and"),
		MarkdownDescription: "`and` when all assertions must pass, `or` when one is enough. `and` by default.",
		Validators:          []validator.String{stringvalidator.OneOf("and", "or")},
	}
	status := int64validator.Between(100, 599)
	resp.Schema = schema.Schema{
		MarkdownDescription: "An HTTP, TCP or ping monitor. Set exactly one of `http`, `tcp` and `ping`. Browser checks are not supported yet.",
		Attributes: map[string]schema.Attribute{
			"id":   idAttribute(),
			"name": nameAttribute(),
			"url": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Full URL for `http`. Hostname or IP address for `tcp` and `ping`. A URL with a login or a query string needs the permission **Set headers, tokens and private URLs**; pass it through a sensitive variable.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 2048), trimmed},
			},
			"regions": schema.SetAttribute{
				ElementType: types.StringType, Required: true, MarkdownDescription: "Where checks run: `EU`, `NA`, `RU`, `AS`, `SA`, `OC`, `AF`. Your plan limits their number. A region without Upwatchly servers is refused. Checks run from `EU` now.",
				Validators: []validator.Set{setvalidator.SizeAtLeast(1), setvalidator.ValueStringsAre(stringvalidator.OneOf("EU", "NA", "RU", "AS", "SA", "OC", "AF"))},
			},
			"interval_seconds": schema.Int64Attribute{
				Optional: true, Computed: true, MarkdownDescription: "Seconds between checks. Your plan sets the minimum. A new monitor gets 60 or the plan minimum, whichever is longer.",
				Validators: []validator.Int64{int64validator.Between(30, 3600)}, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"timeout_seconds":     number("Seconds to wait for a check.", 30, int64validator.Between(5, 120)),
			"alert_recipient_ids": recipientsAttribute(),
			"linked_domain_id": schema.StringAttribute{
				Optional: true, MarkdownDescription: "ID of the domain shown with this monitor. Its name must match the host in `url`.", Validators: []validator.String{uuidValidator},
			},
			"paused": pausedAttribute(),
			"http": schema.SingleNestedAttribute{
				Optional: true, MarkdownDescription: "HTTP check. Use `{}` for the default settings.", PlanModifiers: typeChange,
				Attributes: map[string]schema.Attribute{
					"method": schema.StringAttribute{
						Optional: true, Computed: true, Default: stringdefault.StaticString("GET"), MarkdownDescription: "Request method. `GET` by default.",
						Validators: []validator.String{stringvalidator.OneOf("GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS")},
					},
					"follow_redirects":    flag("Follow redirects.", true),
					"max_redirects":       number("How many redirects to follow.", 5, int64validator.Between(1, 10)),
					"disable_keep_alives": flag("Open a new connection for each request.", false),
					"headers": schema.MapAttribute{
						ElementType: types.StringType, Optional: true, Sensitive: true,
						MarkdownDescription: "Request headers. Needs the permission **Set headers, tokens and private URLs**. The API returns only their names, so a value changed in Upwatchly is not noticed.",
						Validators:          []validator.Map{mapvalidator.SizeBetween(1, 50)},
					},
					"body": schema.StringAttribute{
						Optional: true, Sensitive: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 50000)},
						MarkdownDescription: "Request body. Needs the permission **Set headers, tokens and private URLs**. The API does not return it, so a change made in Upwatchly is not noticed.",
					},
					"expected_status_from": number("Lowest successful status code.", 200, status),
					"expected_status_to":   number("Highest successful status code.", 299, status),
					"assertions":           assertions,
					"assertions_logic":     logic,
				},
			},
			"tcp": schema.SingleNestedAttribute{
				Optional: true, MarkdownDescription: "TCP connection check.", PlanModifiers: typeChange,
				Attributes: map[string]schema.Attribute{
					"port":             schema.Int64Attribute{Required: true, MarkdownDescription: "Port number.", Validators: []validator.Int64{int64validator.Between(1, 65535)}},
					"tls":              flag("Connect with TLS.", false),
					"assertions":       assertions,
					"assertions_logic": logic,
				},
			},
			"ping": schema.SingleNestedAttribute{
				Optional: true, MarkdownDescription: "ICMP ping check. It has no settings, use `{}`.", PlanModifiers: typeChange,
				Attributes: map[string]schema.Attribute{},
			},
			"notification": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "When to send alerts. Settings you leave out are not managed by Terraform. Removing a setting here keeps its last value in Upwatchly.",
				Attributes: map[string]schema.Attribute{
					"triggers": schema.SetAttribute{
						ElementType: types.StringType, Optional: true, MarkdownDescription: "Events that send an alert, such as `down` and `recovers`.",
						Validators:    []validator.Set{setvalidator.SizeBetween(1, 5)},
						PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
					},
					"alert_delay_seconds":        setting("Seconds to wait before the first alert.", int64validator.Between(0, 86400)),
					"repeat_every_minutes":       setting("Minutes between repeated alerts. `0` turns them off.", int64validator.AtLeast(0)),
					"max_repeats":                setting("How many times to repeat an alert.", int64validator.AtLeast(0)),
					"confirmation_grace_seconds": setting("Seconds a failure must last to be confirmed.", int64validator.AtLeast(0)),
					"min_confirmations":          setting("Failed checks needed to confirm an incident. Your plan may raise it.", int64validator.AtLeast(1)),
					"min_regions":                setting("Regions that must see the failure.", int64validator.Between(1, 7)),
				},
			},
		},
	}
}

func (r *monitorResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("http"), path.MatchRoot("tcp"), path.MatchRoot("ping")),
	}
}

func (r *monitorResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var target types.String
	var check types.Object
	var from, to types.Int64
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("url"), &target)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http"), &check)...)
	if resp.Diagnostics.HasError() || check.IsUnknown() {
		return
	}
	if known(check) {
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http").AtName("expected_status_from"), &from)...)
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http").AtName("expected_status_to"), &to)...)
		low, high := int64(200), int64(299)
		if known(from) {
			low = from.ValueInt64()
		}
		if known(to) {
			high = to.ValueInt64()
		}
		if !from.IsUnknown() && !to.IsUnknown() && low > high {
			resp.Diagnostics.AddAttributeError(path.Root("http").AtName("expected_status_from"), "Invalid status range",
				fmt.Sprintf("The range starts at %d and ends at %d.", low, high))
		}
	}
	if !known(target) {
		return
	}
	if known(check) {
		parsed, err := url.Parse(target.ValueString())
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			// The parse error repeats the URL, which may hold a secret.
			resp.Diagnostics.AddAttributeError(path.Root("url"), "Invalid URL", "An http check needs a full URL that starts with http:// or https://.")
		}
	} else if strings.ContainsAny(target.ValueString(), "/?#@") {
		resp.Diagnostics.AddAttributeError(path.Root("url"), "Invalid host", "A tcp or ping check needs a hostname or IP address without a scheme or path.")
	}
}

func assertionBodies(models []assertionModel) []client.Assertion {
	result := make([]client.Assertion, len(models))
	for i, model := range models {
		result[i] = client.Assertion{
			ID: fmt.Sprintf("tf-%d", i+1), Source: model.Source.ValueString(), Operator: model.Operator.ValueString(),
			Property: model.Property.ValueStringPointer(), CaseInsensitive: model.CaseInsensitive.ValueBool(),
		}
		if known(model.Value) {
			result[i].Value = model.Value.ValueString()
		}
	}
	return result
}

func assertionModels(items []client.Assertion) []assertionModel {
	var result []assertionModel
	for _, item := range items {
		model := assertionModel{
			Source: types.StringValue(item.Source), Operator: types.StringValue(item.Operator),
			Property: types.StringPointerValue(item.Property), CaseInsensitive: types.BoolValue(item.CaseInsensitive),
		}
		if item.Value != nil {
			model.Value = types.StringValue(fmt.Sprint(item.Value))
		}
		result = append(result, model)
	}
	return result
}

func (m *monitorModel) body(ctx context.Context, prior *monitorModel, diags *diag.Diagnostics) map[string]any {
	body := map[string]any{
		"name": m.Name.ValueString(), "regions": setStrings(ctx, m.Regions, diags),
		"timeout": m.TimeoutSeconds.ValueInt64(), "linkedDomainId": m.LinkedDomainID.ValueStringPointer(),
	}
	// Resending an unchanged private URL would need secrets.write.
	if prior == nil || !m.URL.Equal(prior.URL) {
		body["url"] = m.URL.ValueString()
	}
	putInt(body, "interval", m.IntervalSeconds)
	putStrings(ctx, body, "alertRecipientIds", m.AlertRecipientIDs, diags)
	switch {
	case m.HTTP != nil:
		settings := map[string]any{
			"type": "http", "method": m.HTTP.Method.ValueString(), "followRedirects": m.HTTP.FollowRedirects.ValueBool(),
			"maxRedirects": m.HTTP.MaxRedirects.ValueInt64(), "disableKeepAlives": m.HTTP.DisableKeepAlives.ValueBool(),
			"expectedStatusCodeRange": client.StatusRange{From: m.HTTP.ExpectedStatusFrom.ValueInt64(), To: m.HTTP.ExpectedStatusTo.ValueInt64()},
			"assertions":              assertionBodies(m.HTTP.Assertions), "assertionsLogic": m.HTTP.AssertionsLogic.ValueString(),
		}
		old := &httpModel{Headers: types.MapNull(types.StringType)}
		if prior != nil && prior.HTTP != nil {
			old = prior.HTTP
		}
		// Any headers or body in a request need secrets.write, so send them only when they change.
		if !m.HTTP.Headers.Equal(old.Headers) {
			headers := map[string]string{}
			// A null map would become null in JSON, which the API rejects.
			if known(m.HTTP.Headers) {
				diags.Append(m.HTTP.Headers.ElementsAs(ctx, &headers, false)...)
			}
			settings["headers"] = headers
		}
		if !m.HTTP.Body.Equal(old.Body) {
			settings["body"] = m.HTTP.Body.ValueString()
		}
		body["configuration"] = settings
	case m.TCP != nil:
		body["configuration"] = map[string]any{
			"type": "tcp", "port": m.TCP.Port.ValueInt64(), "tls": m.TCP.TLS.ValueBool(),
			"assertions": assertionBodies(m.TCP.Assertions), "assertionsLogic": m.TCP.AssertionsLogic.ValueString(),
		}
	default:
		body["configuration"] = map[string]any{"type": "ping"}
	}
	if n := m.Notification; n != nil {
		policy, confirmation := map[string]any{}, map[string]any{}
		putStrings(ctx, policy, "triggers", n.Triggers, diags)
		putInt(policy, "alertDelaySeconds", n.AlertDelaySeconds)
		putInt(policy, "repeatEveryMinutes", n.RepeatEveryMinutes)
		putInt(policy, "maxRepeats", n.MaxRepeats)
		putInt(confirmation, "graceSeconds", n.GraceSeconds)
		putInt(confirmation, "minConfirmations", n.MinConfirmations)
		putInt(confirmation, "minRegions", n.MinRegions)
		if len(confirmation) > 0 {
			policy["confirmation"] = confirmation
		}
		if len(policy) > 0 {
			body["notificationPolicy"] = policy
		}
	}
	return body
}

func orDefault[T any](value *T, fallback T) T {
	if value == nil {
		return fallback
	}
	return *value
}

// managed returns the saved number only for a setting that is in the configuration.
func managed(current types.Int64, saved *int64) types.Int64 {
	if current.IsNull() {
		return current
	}
	return types.Int64PointerValue(saved)
}

// apply copies the saved settings. Secret values never come back, so they stay as they were
// unless Upwatchly reports that they are gone or different.
func (m *monitorModel) apply(data client.Monitor, diags *diag.Diagnostics) {
	m.ID = types.StringValue(data.ID)
	m.Name = types.StringValue(data.Name)
	m.Regions = stringSet(data.Regions)
	m.IntervalSeconds = types.Int64Value(data.Interval)
	m.TimeoutSeconds = types.Int64Value(data.Timeout)
	m.AlertRecipientIDs = stringSet(data.AlertRecipientIDs)
	m.LinkedDomainID = types.StringPointerValue(data.LinkedDomainID)
	m.Paused = types.BoolValue(data.IsPaused)
	if !data.URLHidden {
		m.URL = types.StringPointerValue(data.URL)
	} else if !strings.ContainsAny(m.URL.ValueString(), "?#@") {
		m.URL = types.StringNull()
	}

	settings := data.Configuration
	http := m.HTTP
	m.HTTP, m.TCP, m.Ping = nil, nil, nil
	switch settings.Type {
	case "http":
		if http == nil {
			http = &httpModel{Headers: types.MapNull(types.StringType)}
		}
		http.Method = types.StringValue(orDefault(settings.Method, "GET"))
		http.FollowRedirects = types.BoolValue(orDefault(settings.FollowRedirects, true))
		http.MaxRedirects = types.Int64Value(orDefault(settings.MaxRedirects, 5))
		http.DisableKeepAlives = types.BoolValue(orDefault(settings.DisableKeepAlives, false))
		expected := orDefault(settings.ExpectedStatusCodeRange, client.StatusRange{From: 200, To: 299})
		http.ExpectedStatusFrom, http.ExpectedStatusTo = types.Int64Value(expected.From), types.Int64Value(expected.To)
		http.Assertions = assertionModels(settings.Assertions)
		http.AssertionsLogic = types.StringValue(orDefault(settings.AssertionsLogic, "and"))
		names := make([]string, 0, len(http.Headers.Elements()))
		for name := range http.Headers.Elements() {
			names = append(names, name)
		}
		slices.Sort(names)
		slices.Sort(settings.HeaderNames)
		if !slices.Equal(names, settings.HeaderNames) {
			http.Headers = types.MapNull(types.StringType)
			if len(settings.HeaderNames) > 0 {
				// Empty values stand for the hidden ones and make the difference visible in a plan.
				values := map[string]string{}
				for _, name := range settings.HeaderNames {
					values[name] = ""
				}
				headers, more := types.MapValueFrom(context.Background(), types.StringType, values)
				diags.Append(more...)
				http.Headers = headers
			}
		}
		if !settings.HasBody {
			http.Body = types.StringNull()
		} else if http.Body.IsNull() {
			// As with headers: a body exists, but only its presence is known.
			http.Body = types.StringValue("")
		}
		m.HTTP = http
	case "tcp":
		m.TCP = &tcpModel{
			Port: types.Int64PointerValue(settings.Port), TLS: types.BoolValue(orDefault(settings.TLS, false)),
			Assertions: assertionModels(settings.Assertions), AssertionsLogic: types.StringValue(orDefault(settings.AssertionsLogic, "and")),
		}
	case "ping":
		m.Ping = &pingModel{}
	default:
		diags.AddError("This type of monitor is not supported",
			"The monitor is of type "+settings.Type+". The provider supports http, tcp and ping. Manage this monitor in Upwatchly.")
	}

	if n := m.Notification; n != nil {
		policy := data.NotificationPolicy
		if !n.Triggers.IsNull() {
			n.Triggers = stringSet(policy.Triggers)
		}
		n.AlertDelaySeconds = managed(n.AlertDelaySeconds, policy.AlertDelaySeconds)
		n.RepeatEveryMinutes = managed(n.RepeatEveryMinutes, policy.RepeatEveryMinutes)
		n.MaxRepeats = managed(n.MaxRepeats, policy.MaxRepeats)
		var grace, confirmations, regions *int64
		if c := policy.Confirmation; c != nil {
			grace, confirmations, regions = c.GraceSeconds, c.MinConfirmations, c.MinRegions
		}
		n.GraceSeconds = managed(n.GraceSeconds, grace)
		n.MinConfirmations = managed(n.MinConfirmations, confirmations)
		n.MinRegions = managed(n.MinRegions, regions)
	}
}

func (r *monitorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan monitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := plan.body(ctx, nil, &resp.Diagnostics)
	var data client.Monitor
	if !r.create(ctx, body, plan.Paused, resp, &data) {
		return
	}
	plan.apply(data, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *monitorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state monitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	var data client.Monitor
	if !r.read(ctx, state.ID, req, resp, &data) {
		return
	}
	state.apply(data, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

func (r *monitorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state monitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var data client.Monitor
	if !r.update(ctx, state.ID, req.Private, plan.Paused, state.Paused, plan.body(ctx, &state, &resp.Diagnostics), &resp.Diagnostics) ||
		!r.refresh(ctx, state.ID, resp, &data) {
		return
	}
	plan.apply(data, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *monitorResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state monitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if !resp.Diagnostics.HasError() {
		r.remove(ctx, state.ID, req.Private, &resp.Diagnostics)
	}
}
