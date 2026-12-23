package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

type serverResource struct{ base }

func newServerResource() resource.Resource {
	return &serverResource{base{kind: "server", path: "/v1/servers"}}
}

type serverModel struct {
	ID                    types.String `tfsdk:"id"`
	Name                  types.String `tfsdk:"name"`
	Description           types.String `tfsdk:"description"`
	ReportIntervalSeconds types.Int64  `tfsdk:"report_interval_seconds"`
	GracePeriodSeconds    types.Int64  `tfsdk:"grace_period_seconds"`
	CPUThreshold          types.Int64  `tfsdk:"cpu_threshold_percent"`
	CPUDuration           types.Int64  `tfsdk:"cpu_duration_minutes"`
	RAMThreshold          types.Int64  `tfsdk:"ram_threshold_percent"`
	DiskThreshold         types.Int64  `tfsdk:"disk_threshold_percent"`
	MutedMounts           types.Set    `tfsdk:"disk_alert_muted_mounts"`
	AlertRecipientIDs     types.Set    `tfsdk:"alert_recipient_ids"`
	Paused                types.Bool   `tfsdk:"paused"`
	AgentToken            types.String `tfsdk:"agent_token"`
}

func (r *serverResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	number := func(description string, value int64, check validator.Int64) schema.Int64Attribute {
		return schema.Int64Attribute{
			Optional: true, Computed: true, Default: int64default.StaticInt64(value),
			MarkdownDescription: fmt.Sprintf("%s `%d` by default.", description, value), Validators: []validator.Int64{check},
		}
	}
	percent := int64validator.Between(1, 100)
	resp.Schema = schema.Schema{
		MarkdownDescription: "A server that reports to Upwatchly through the metrics agent.",
		Attributes: map[string]schema.Attribute{
			"id":   idAttribute(),
			"name": nameAttribute(),
			"description": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Notes about the server.", Validators: []validator.String{stringvalidator.LengthBetween(1, 4000)},
			},
			"report_interval_seconds": number("Seconds between reports. Your plan sets the minimum.", 60, int64validator.AtLeast(10)),
			"grace_period_seconds":    number("How many seconds a report may be late.", 120, int64validator.AtLeast(30)),
			"cpu_threshold_percent":   number("CPU usage that triggers an alert.", 90, percent),
			"cpu_duration_minutes":    number("How many minutes CPU usage must stay above the threshold.", 5, int64validator.AtLeast(1)),
			"ram_threshold_percent":   number("Memory usage that triggers an alert.", 90, percent),
			"disk_threshold_percent":  number("Disk usage that triggers an alert.", 85, percent),
			"disk_alert_muted_mounts": schema.SetAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
				MarkdownDescription: "Mount points without disk alerts.",
				Validators:          []validator.Set{setvalidator.SizeAtMost(100), setvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, 1024))},
			},
			"alert_recipient_ids": recipientsAttribute(),
			"paused":              pausedAttribute(),
			"agent_token": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "Token for the metrics agent. Needs the permission **View agent tokens**, otherwise it is empty.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (m *serverModel) body(ctx context.Context, diags *diag.Diagnostics) map[string]any {
	body := map[string]any{
		"name": m.Name.ValueString(), "description": m.Description.ValueStringPointer(),
		"reportInterval": m.ReportIntervalSeconds.ValueInt64(), "gracePeriod": m.GracePeriodSeconds.ValueInt64(),
		"thresholds": client.Thresholds{
			CPUPercent: m.CPUThreshold.ValueInt64(), CPUDurationMinutes: m.CPUDuration.ValueInt64(),
			RAMPercent: m.RAMThreshold.ValueInt64(), DiskPercent: m.DiskThreshold.ValueInt64(),
		},
		"diskAlertMutedMounts": setStrings(ctx, m.MutedMounts, diags),
	}
	putStrings(ctx, body, "alertRecipientIds", m.AlertRecipientIDs, diags)
	return body
}

func (m *serverModel) apply(data client.Server) {
	m.ID = types.StringValue(data.ID)
	m.Name = types.StringValue(data.Name)
	m.Description = types.StringNull()
	if data.Description != nil && *data.Description != "" {
		m.Description = types.StringValue(*data.Description)
	}
	m.ReportIntervalSeconds = types.Int64Value(data.ReportInterval)
	m.GracePeriodSeconds = types.Int64Value(data.GracePeriod)
	m.CPUThreshold = types.Int64Value(data.Thresholds.CPUPercent)
	m.CPUDuration = types.Int64Value(data.Thresholds.CPUDurationMinutes)
	m.RAMThreshold = types.Int64Value(data.Thresholds.RAMPercent)
	m.DiskThreshold = types.Int64Value(data.Thresholds.DiskPercent)
	m.MutedMounts = stringSet(data.DiskAlertMutedMounts)
	m.AlertRecipientIDs = stringSet(data.AlertRecipientIDs)
	m.Paused = types.BoolValue(data.IsPaused)
}

// applyWrite keeps the planned interval, because Terraform rejects any other value after an apply.
func (m *serverModel) applyWrite(data client.Server, diags *diag.Diagnostics) {
	planned := m.ReportIntervalSeconds
	m.apply(data)
	if planned.ValueInt64() != data.ReportInterval {
		diags.AddWarning("Your plan does not allow this report interval", fmt.Sprintf(
			"Upwatchly saved %d seconds instead of %d. Set report_interval_seconds = %d, or every plan will show a change.",
			data.ReportInterval, planned.ValueInt64(), data.ReportInterval))
		m.ReportIntervalSeconds = planned
	}
}

func (r *serverResource) agentToken(ctx context.Context, id types.String, warn bool, diags *diag.Diagnostics) types.String {
	return r.secret(ctx, "get_server_agent_token", id, "agent-token", warn, diags)
}

func (r *serverResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	body := plan.body(ctx, &resp.Diagnostics)
	var data client.Server
	if !r.create(ctx, body, plan.Paused, resp, &data) {
		return
	}
	plan.applyWrite(data, &resp.Diagnostics)
	plan.AgentToken = r.agentToken(ctx, plan.ID, true, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serverResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	var data client.Server
	if !r.read(ctx, state.ID, req, resp, &data) {
		return
	}
	state.apply(data)
	state.AgentToken = r.agentToken(ctx, state.ID, false, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

func (r *serverResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var data client.Server
	if !r.update(ctx, state.ID, req.Private, plan.Paused, state.Paused, plan.body(ctx, &resp.Diagnostics), &resp.Diagnostics) ||
		!r.refresh(ctx, state.ID, resp, &data) {
		return
	}
	plan.applyWrite(data, &resp.Diagnostics)
	if plan.AgentToken.IsUnknown() {
		plan.AgentToken = r.agentToken(ctx, state.ID, true, &resp.Diagnostics)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serverResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if !resp.Diagnostics.HasError() {
		r.remove(ctx, state.ID, req.Private, &resp.Diagnostics)
	}
}
