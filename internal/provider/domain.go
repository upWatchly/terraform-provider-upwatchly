package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

type domainResource struct{ base }

func newDomainResource() resource.Resource {
	return &domainResource{base{kind: "domain", path: "/v1/domains"}}
}

type domainModel struct {
	ID                types.String `tfsdk:"id"`
	DomainName        types.String `tfsdk:"domain_name"`
	Name              types.String `tfsdk:"name"`
	CheckSSL          types.Bool   `tfsdk:"check_ssl"`
	CheckWhois        types.Bool   `tfsdk:"check_whois"`
	AlertRecipientIDs types.Set    `tfsdk:"alert_recipient_ids"`
	Paused            types.Bool   `tfsdk:"paused"`
}

// The same rule as in the API. It does not accept punycode top-level domains yet.
var domainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,}$`)

func (r *domainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	name := nameAttribute()
	name.Required, name.Optional, name.Computed = false, true, true
	name.MarkdownDescription = "Name shown in Upwatchly. A new domain gets its `domain_name` by default."
	name.PlanModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A domain whose certificate and registration Upwatchly checks.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"domain_name": schema.StringAttribute{
				Required: true, MarkdownDescription: "Lowercase hostname, such as `example.com`. Changing it creates a new domain.",
				Validators: []validator.String{
					stringvalidator.LengthAtMost(253),
					stringvalidator.RegexMatches(domainPattern, "must be a lowercase hostname without a scheme, port or path"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": name,
			"check_ssl": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(true), MarkdownDescription: "Check the TLS certificate. `true` by default.",
			},
			"check_whois": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(true), MarkdownDescription: "Check the registration. `true` by default.",
			},
			"alert_recipient_ids": recipientsAttribute(),
			"paused":              pausedAttribute(),
		},
	}
}

func (r *domainResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config domainModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	off := func(value types.Bool) bool { return known(value) && !value.ValueBool() }
	if off(config.CheckSSL) && off(config.CheckWhois) {
		resp.Diagnostics.AddAttributeError(path.Root("check_ssl"), "No checks are turned on", "Turn on check_ssl or check_whois. To stop all checks, set paused = true.")
	}
}

func (m *domainModel) body(ctx context.Context, diags *diag.Diagnostics) map[string]any {
	body := map[string]any{"enabledChecks": client.EnabledChecks{SSL: m.CheckSSL.ValueBool(), Whois: m.CheckWhois.ValueBool()}}
	putString(body, "name", m.Name)
	putStrings(ctx, body, "alertRecipientIds", m.AlertRecipientIDs, diags)
	return body
}

func (m *domainModel) apply(data client.Domain) {
	m.ID = types.StringValue(data.ID)
	m.Name = types.StringValue(data.Name)
	m.DomainName = types.StringValue(data.DomainName)
	m.CheckSSL = types.BoolValue(data.EnabledChecks.SSL)
	m.CheckWhois = types.BoolValue(data.EnabledChecks.Whois)
	m.AlertRecipientIDs = stringSet(data.AlertRecipientIDs)
	m.Paused = types.BoolValue(data.IsPaused)
}

func (r *domainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	body := plan.body(ctx, &resp.Diagnostics)
	body["domainName"] = plan.DomainName.ValueString()
	var data client.Domain
	if !r.create(ctx, body, plan.Paused, resp, &data) {
		return
	}
	plan.apply(data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *domainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	var data client.Domain
	if !r.read(ctx, state.ID, req, resp, &data) {
		return
	}
	state.apply(data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *domainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var data client.Domain
	if !r.update(ctx, state.ID, req.Private, plan.Paused, state.Paused, plan.body(ctx, &resp.Diagnostics), &resp.Diagnostics) ||
		!r.refresh(ctx, state.ID, resp, &data) {
		return
	}
	plan.apply(data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *domainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if !resp.Diagnostics.HasError() {
		r.remove(ctx, state.ID, req.Private, &resp.Diagnostics)
	}
}
