package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

type healthcheckResource struct{ base }

func newHealthcheckResource() resource.Resource {
	return &healthcheckResource{base{kind: "healthcheck", path: "/v1/healthchecks"}}
}

type healthcheckModel struct {
	ID                 types.String `tfsdk:"id"`
	Name               types.String `tfsdk:"name"`
	IntervalSeconds    types.Int64  `tfsdk:"interval_seconds"`
	CronExpression     types.String `tfsdk:"cron_expression"`
	Timezone           types.String `tfsdk:"timezone"`
	GracePeriodSeconds types.Int64  `tfsdk:"grace_period_seconds"`
	AlertRecipientIDs  types.Set    `tfsdk:"alert_recipient_ids"`
	Paused             types.Bool   `tfsdk:"paused"`
	PingURL            types.String `tfsdk:"ping_url"`
}

func (r *healthcheckResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A scheduled job that must ping Upwatchly after each run.",
		Attributes: map[string]schema.Attribute{
			"id":   idAttribute(),
			"name": nameAttribute(),
			"interval_seconds": schema.Int64Attribute{
				Optional: true, MarkdownDescription: "Seconds between pings. Set either this or `cron_expression`.",
				Validators: []validator.Int64{int64validator.AtLeast(1)},
			},
			"cron_expression": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Cron schedule of the job, such as `0 3 * * *`.",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 128), trimmed},
			},
			"timezone": schema.StringAttribute{
				Optional: true, Computed: true, MarkdownDescription: "Time zone of the cron schedule, such as `Europe/Paris`. `UTC` by default.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 64), trimmed, stringvalidator.AlsoRequires(path.MatchRoot("cron_expression")),
				},
			},
			"grace_period_seconds": schema.Int64Attribute{
				Required: true, MarkdownDescription: "How many seconds a ping may be late.",
				Validators: []validator.Int64{int64validator.AtLeast(0)},
			},
			"alert_recipient_ids": recipientsAttribute(),
			"paused":              pausedAttribute(),
			"ping_url": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "Private URL that the job must call. Needs the permission **View ping URLs**, otherwise it is empty.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *healthcheckResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("interval_seconds"), path.MatchRoot("cron_expression")),
	}
}

func (m *healthcheckModel) body(ctx context.Context, diags *diag.Diagnostics) map[string]any {
	body := map[string]any{"name": m.Name.ValueString(), "gracePeriod": m.GracePeriodSeconds.ValueInt64()}
	if m.CronExpression.IsNull() {
		body["scheduleKind"] = "interval"
		body["checkInterval"] = m.IntervalSeconds.ValueInt64()
	} else {
		body["scheduleKind"] = "cron"
		body["cronExpression"] = m.CronExpression.ValueString()
		body["timezone"] = "UTC"
		putString(body, "timezone", m.Timezone)
	}
	putStrings(ctx, body, "alertRecipientIds", m.AlertRecipientIDs, diags)
	return body
}

func (m *healthcheckModel) apply(data client.Healthcheck) {
	m.ID = types.StringValue(data.ID)
	m.Name = types.StringValue(data.Name)
	m.GracePeriodSeconds = types.Int64Value(data.GracePeriod)
	m.AlertRecipientIDs = stringSet(data.AlertRecipientIDs)
	m.Paused = types.BoolValue(data.IsPaused)
	if data.ScheduleKind == "cron" {
		m.IntervalSeconds = types.Int64Null()
		m.CronExpression = types.StringPointerValue(data.CronExpression)
		m.Timezone = types.StringPointerValue(data.Timezone)
	} else {
		m.IntervalSeconds = types.Int64PointerValue(data.CheckInterval)
		m.CronExpression = types.StringNull()
		m.Timezone = types.StringNull()
	}
}

func (r *healthcheckResource) pingURL(ctx context.Context, id types.String, warn bool, diags *diag.Diagnostics) types.String {
	return r.secret(ctx, "get_healthcheck_ping_url", id, "ping-url", warn, diags)
}

func (r *healthcheckResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan healthcheckModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	body := plan.body(ctx, &resp.Diagnostics)
	var data client.Healthcheck
	if !r.create(ctx, body, plan.Paused, resp, &data) {
		return
	}
	plan.apply(data)
	plan.PingURL = r.pingURL(ctx, plan.ID, true, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *healthcheckResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state healthcheckModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	var data client.Healthcheck
	if !r.read(ctx, state.ID, req, resp, &data) {
		return
	}
	state.apply(data)
	// The URL never changes, so one read is enough.
	if state.PingURL.IsNull() {
		state.PingURL = r.pingURL(ctx, state.ID, false, &resp.Diagnostics)
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

func (r *healthcheckResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state healthcheckModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var data client.Healthcheck
	if !r.update(ctx, state.ID, req.Private, plan.Paused, state.Paused, plan.body(ctx, &resp.Diagnostics), &resp.Diagnostics) ||
		!r.refresh(ctx, state.ID, resp, &data) {
		return
	}
	plan.apply(data)
	if plan.PingURL.IsUnknown() {
		plan.PingURL = r.pingURL(ctx, state.ID, true, &resp.Diagnostics)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *healthcheckResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state healthcheckModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if !resp.Diagnostics.HasError() {
		r.remove(ctx, state.ID, req.Private, &resp.Diagnostics)
	}
}
