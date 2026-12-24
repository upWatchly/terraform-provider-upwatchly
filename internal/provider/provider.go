// Package provider implements the Upwatchly Terraform provider.
package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

type upwatchlyProvider struct{ version string }

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &upwatchlyProvider{version: version} }
}

type providerModel struct {
	APIKey      types.String `tfsdk:"api_key"`
	WorkspaceID types.String `tfsdk:"workspace_id"`
	BaseURL     types.String `tfsdk:"base_url"`
}

func (p *upwatchlyProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "upwatchly"
	resp.Version = p.version
}

func (p *upwatchlyProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage [Upwatchly](https://upwatchly.com) monitors, healthchecks, domains, servers and alert recipients.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				Optional: true, Sensitive: true,
				MarkdownDescription: "Public API key. Can also be set with `UPWATCHLY_API_KEY`. MCP keys do not work here.",
			},
			"workspace_id": schema.StringAttribute{
				Optional: true, Validators: []validator.String{uuidValidator},
				MarkdownDescription: "Workspace for new resources. Required with a key for the entire organization. Can also be set with `UPWATCHLY_WORKSPACE_ID`.",
			},
			"base_url": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "API address, `" + client.DefaultBaseURL + "` by default. Can also be set with `UPWATCHLY_BASE_URL`.",
			},
		},
	}
}

func setting(value types.String, env string) string {
	if !value.IsNull() {
		return value.ValueString()
	}
	return os.Getenv(env)
}

func (p *upwatchlyProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.APIKey.IsUnknown() || config.WorkspaceID.IsUnknown() || config.BaseURL.IsUnknown() {
		resp.Diagnostics.AddError("Provider settings are not known yet",
			"Set api_key, workspace_id and base_url to values that do not depend on resources created in the same run.")
		return
	}
	key := setting(config.APIKey, "UPWATCHLY_API_KEY")
	if key == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Missing API key",
			"Set api_key or the UPWATCHLY_API_KEY environment variable. Create a Public API key on the API keys page in Upwatchly.")
		return
	}
	workspace := setting(config.WorkspaceID, "UPWATCHLY_WORKSPACE_ID")
	api, err := client.New(client.Config{
		BaseURL: setting(config.BaseURL, "UPWATCHLY_BASE_URL"), APIKey: key, WorkspaceID: workspace,
		UserAgent: "terraform-provider-upwatchly/" + p.version,
	})
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("base_url"), "Invalid API address", err.Error())
		return
	}
	access, err := api.Access(ctx)
	if err != nil {
		addError(&resp.Diagnostics, "Could not check the API key", err)
		return
	}
	if access.Workspace != nil {
		if workspace != "" && workspace != access.Workspace.ID {
			resp.Diagnostics.AddAttributeError(path.Root("workspace_id"), "The API key belongs to another workspace",
				"The key works in workspace "+access.Workspace.ID+", but workspace_id is "+workspace+".")
			return
		}
		workspace = access.Workspace.ID
	}
	data := &providerData{client: api, workspace: workspace, everyWorkspace: access.Workspace == nil, operations: map[string]bool{}}
	for _, operation := range access.Operations {
		data.operations[operation] = true
	}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func (p *upwatchlyProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newMonitorResource, newHealthcheckResource, newDomainResource, newServerResource, newRecipientResource,
	}
}

func (p *upwatchlyProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{newRecipientDataSource, newDomainDataSource}
}
