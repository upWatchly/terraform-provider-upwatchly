package provider

import (
	"context"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

type recipientResource struct{ base }

func newRecipientResource() resource.Resource {
	return &recipientResource{base{kind: "alert_recipient", path: "/v1/alert-recipients"}}
}

type recipientModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Channel           types.String `tfsdk:"channel"`
	Destination       types.String `tfsdk:"destination"`
	MaskedDestination types.String `tfsdk:"masked_destination"`
	Active            types.Bool   `tfsdk:"active"`
}

func (r *recipientResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A person or chat that gets alerts by email or Telegram.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"name": schema.StringAttribute{
				Required: true, MarkdownDescription: "Name shown in Upwatchly. It must differ from `destination`.",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 255), trimmed},
			},
			"channel": schema.StringAttribute{
				Required: true, MarkdownDescription: "`email` or `telegram`. Changing it creates a new recipient.",
				Validators:    []validator.String{stringvalidator.OneOf("email", "telegram")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"destination": schema.StringAttribute{
				Required: true, Sensitive: true,
				MarkdownDescription: "Email address, or Telegram chat ID. The chat must have the Upwatchly bot in it. The API returns only a masked value.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 254), trimmed},
			},
			"masked_destination": schema.StringAttribute{Computed: true, MarkdownDescription: "Destination as Upwatchly shows it."},
			"active":             schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the recipient gets alerts."},
		},
	}
}

var telegramChat = regexp.MustCompile(`^-?[1-9][0-9]{0,15}$`)

func (r *recipientResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config recipientModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || !known(config.Destination) {
		return
	}
	destination := config.Destination.ValueString()
	switch config.Channel.ValueString() {
	case "telegram":
		if !telegramChat.MatchString(destination) {
			resp.Diagnostics.AddAttributeError(path.Root("destination"), "Invalid Telegram chat", "Use the numeric chat ID, such as 123456789 or -1001234567890.")
		}
	case "email":
		if strings.Count(destination, "@") != 1 {
			resp.Diagnostics.AddAttributeError(path.Root("destination"), "Invalid email address", "Use one email address, such as ops@example.com.")
		}
	}
	// Upwatchly treats such a name as missing and would report a change on every plan.
	if known(config.Name) && strings.EqualFold(config.Name.ValueString(), destination) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "The name repeats the destination", "Give the recipient a name of its own.")
	}
}

func (m *recipientModel) apply(data client.Recipient) {
	m.ID = types.StringValue(data.ID)
	m.Name = types.StringPointerValue(data.Name)
	m.Channel = types.StringValue(data.Channel)
	m.MaskedDestination = types.StringValue(data.MaskedDestination)
	m.Active = types.BoolValue(data.Active)
}

func (r *recipientResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan recipientModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !r.permits(&resp.Diagnostics, "create_alert_recipient", "get_alert_recipient") {
		return
	}
	id, err := r.client.Create(ctx, r.path, map[string]any{
		"name": plan.Name.ValueString(), "channel": plan.Channel.ValueString(), "destination": plan.Destination.ValueString(),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Could not create the alert recipient", err)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	r.remember(ctx, resp.Private, "", &resp.Diagnostics)
	var data client.Recipient
	if err := r.client.Get(ctx, r.path+"/"+id, &data); err != nil {
		addError(&resp.Diagnostics, "The alert recipient was created, but could not be read", err)
		return
	}
	r.remember(ctx, resp.Private, data.Current(), &resp.Diagnostics)
	plan.apply(data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *recipientResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state recipientModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !r.permits(&resp.Diagnostics, "get_alert_recipient") {
		return
	}
	var data client.Recipient
	err := r.client.Get(ctx, r.item(state.ID), &data)
	if client.IsNotFound(err) {
		if r.missing(ctx, req.Private, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		}
		return
	}
	if err != nil {
		addError(&resp.Diagnostics, "Could not read the alert recipient", err)
		return
	}
	// Another mask means that the address was changed in Upwatchly.
	if known(state.MaskedDestination) && state.MaskedDestination.ValueString() != data.MaskedDestination {
		state.Destination = types.StringNull()
	}
	state.apply(data)
	r.remember(ctx, resp.Private, data.Current(), &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *recipientResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state recipientModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The API checks links to other workspaces when it gets a destination, so send only what changed.
	body := map[string]any{}
	if !plan.Name.Equal(state.Name) {
		body["name"] = plan.Name.ValueString()
	}
	if !plan.Destination.Equal(state.Destination) {
		body["destination"] = plan.Destination.ValueString()
	}
	if !r.update(ctx, state.ID, req.Private, types.BoolNull(), types.BoolNull(), body, &resp.Diagnostics) {
		return
	}
	var data client.Recipient
	if err := r.client.Get(ctx, r.item(state.ID), &data); err != nil {
		addError(&resp.Diagnostics, "Could not read the alert recipient", err)
		return
	}
	r.remember(ctx, resp.Private, data.Current(), &resp.Diagnostics)
	plan.apply(data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *recipientResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state recipientModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if !resp.Diagnostics.HasError() {
		r.remove(ctx, state.ID, req.Private, &resp.Diagnostics)
	}
}
