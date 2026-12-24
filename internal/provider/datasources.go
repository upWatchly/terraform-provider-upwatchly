package provider

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

type dataBase struct{ base }

func (d *dataBase) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.kind
}

func (d *dataBase) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if data, ok := req.ProviderData.(*providerData); ok {
		d.providerData = data
	} else if req.ProviderData != nil {
		resp.Diagnostics.AddError("Unexpected provider data", "This is a bug in the provider.")
	}
}

// find reads one item by ID, or the only one that matches.
func find[T any](ctx context.Context, d *dataBase, id types.String, query url.Values, match func(T) bool, what string, diags *diag.Diagnostics) (T, bool) {
	var found T
	if known(id) {
		if !d.permits(diags, "get_"+d.kind) {
			return found, false
		}
		if err := d.client.Get(ctx, d.item(id), &found); err != nil {
			addError(diags, "Could not read the "+d.kind, err)
			return found, false
		}
		return found, true
	}
	if !d.permits(diags, "list_"+d.kind+"s") {
		return found, false
	}
	if d.everyWorkspace && d.workspace != "" {
		query.Set("workspaceId", d.workspace)
	}
	query.Set("limit", "100")
	items, err := client.List[T](ctx, d.client, d.path, query)
	if err != nil {
		addError(diags, "Could not list "+d.kind+"s", err)
		return found, false
	}
	count := 0
	for _, item := range items {
		if match(item) {
			found = item
			count++
		}
	}
	if count != 1 {
		diags.AddError("Expected exactly one "+d.kind, fmt.Sprintf("Found %d with %s. Use the ID instead.", count, what))
	}
	return found, count == 1
}

type recipientDataSource struct{ dataBase }

func newRecipientDataSource() datasource.DataSource {
	return &recipientDataSource{dataBase{base{kind: "alert_recipient", path: "/v1/alert-recipients"}}}
}

type recipientDataModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Channel           types.String `tfsdk:"channel"`
	MaskedDestination types.String `tfsdk:"masked_destination"`
	Active            types.Bool   `tfsdk:"active"`
}

func (d *recipientDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Finds an alert recipient created outside Terraform.",
		Attributes: map[string]schema.Attribute{
			"id":                 schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "UUID. Set either this or `name`.", Validators: []validator.String{uuidValidator}},
			"name":               schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Exact name."},
			"channel":            schema.StringAttribute{Computed: true, MarkdownDescription: "How the recipient gets alerts."},
			"masked_destination": schema.StringAttribute{Computed: true, MarkdownDescription: "Destination as Upwatchly shows it."},
			"active":             schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the recipient gets alerts."},
		},
	}
}

func (d *recipientDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name"))}
}

func (d *recipientDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config recipientDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := config.Name.ValueString()
	item, ok := find(ctx, &d.dataBase, config.ID, url.Values{}, func(item client.Recipient) bool {
		return item.Name != nil && *item.Name == name
	}, "this name", &resp.Diagnostics)
	if !ok {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &recipientDataModel{
		ID: types.StringValue(item.ID), Name: types.StringPointerValue(item.Name), Channel: types.StringValue(item.Channel),
		MaskedDestination: types.StringValue(item.MaskedDestination), Active: types.BoolValue(item.Active),
	})...)
}

type domainDataSource struct{ dataBase }

func newDomainDataSource() datasource.DataSource {
	return &domainDataSource{dataBase{base{kind: "domain", path: "/v1/domains"}}}
}

type domainDataModel struct {
	ID         types.String `tfsdk:"id"`
	DomainName types.String `tfsdk:"domain_name"`
	Name       types.String `tfsdk:"name"`
	Paused     types.Bool   `tfsdk:"paused"`
}

func (d *domainDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Finds a domain added outside Terraform.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "UUID. Set either this or `domain_name`.", Validators: []validator.String{uuidValidator}},
			"domain_name": schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Hostname, such as `example.com`."},
			"name":        schema.StringAttribute{Computed: true, MarkdownDescription: "Name shown in Upwatchly."},
			"paused":      schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether checks are paused."},
		},
	}
}

func (d *domainDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("domain_name"))}
}

func (d *domainDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config domainDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := config.DomainName.ValueString()
	query := url.Values{}
	if name != "" && len(name) <= 100 {
		query.Set("q", name)
	}
	item, ok := find(ctx, &d.dataBase, config.ID, query, func(item client.Domain) bool {
		return strings.EqualFold(item.DomainName, name)
	}, "this domain_name", &resp.Diagnostics)
	if !ok {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &domainDataModel{
		ID: types.StringValue(item.ID), DomainName: types.StringValue(item.DomainName), Name: types.StringValue(item.Name), Paused: types.BoolValue(item.IsPaused),
	})...)
}
