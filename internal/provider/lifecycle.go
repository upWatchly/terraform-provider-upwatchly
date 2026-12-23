package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/client"
)

// versioned is any settings response.
type versioned interface{ Current() string }

// create saves the ID right after the resource appears, so a later failure cannot lose it.
func (b *base) create(ctx context.Context, body map[string]any, paused types.Bool, resp *resource.CreateResponse, data versioned) bool {
	diags := &resp.Diagnostics
	if diags.HasError() || !b.permits(diags,
		append(b.pauseOperation(paused, false), "create_"+b.kind, "get_"+b.kind, "get_"+b.kind+"_configuration")...) {
		return false
	}
	id, err := b.client.Create(ctx, b.path, body)
	if err != nil {
		addError(diags, "Could not create the "+b.kind, err)
		return false
	}
	diags.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	b.remember(ctx, resp.Private, "", diags)
	const kept = "It exists in Upwatchly. Terraform will replace it on the next apply, unless you run terraform untaint first."
	if paused.ValueBool() {
		if err := b.setPaused(ctx, types.StringValue(id), true); err != nil {
			addError(diags, "The "+b.kind+" was created, but could not be paused. "+kept, err)
			return false
		}
	}
	if err := b.client.Get(ctx, b.path+"/"+id+"/configuration", data); err != nil {
		addError(diags, "The "+b.kind+" was created, but could not be read. "+kept, err)
		return false
	}
	b.remember(ctx, resp.Private, data.Current(), diags)
	return true
}

// read returns false when the state must not be set, either after an error or because the resource is gone.
func (b *base) read(ctx context.Context, id types.String, req resource.ReadRequest, resp *resource.ReadResponse, data versioned) bool {
	if resp.Diagnostics.HasError() || !b.permits(&resp.Diagnostics, "get_"+b.kind+"_configuration") {
		return false
	}
	err := b.client.Get(ctx, b.item(id)+"/configuration", data)
	if client.IsNotFound(err) {
		if b.missing(ctx, req.Private, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		}
		return false
	}
	if err != nil {
		addError(&resp.Diagnostics, "Could not read the "+b.kind, err)
		return false
	}
	b.remember(ctx, resp.Private, data.Current(), &resp.Diagnostics)
	return true
}

// refresh reads the settings after an update.
func (b *base) refresh(ctx context.Context, id types.String, resp *resource.UpdateResponse, data versioned) bool {
	diags := &resp.Diagnostics
	if err := b.client.Get(ctx, b.item(id)+"/configuration", data); err != nil {
		addError(diags, "Could not read the "+b.kind, err)
		return false
	}
	b.remember(ctx, resp.Private, data.Current(), diags)
	return true
}

// secret reads a credential. Without permission it stays empty, so that the resource is still usable.
func (b *base) secret(ctx context.Context, operation string, id types.String, name string, warn bool, diags *diag.Diagnostics) types.String {
	if !b.operations[operation] {
		if warn {
			diags.AddWarning("No permission to read a secret",
				"The value stays empty because the API key may not use "+operation+". "+
					"Edit the key and allow \"View ping URLs\" for healthchecks or \"View agent tokens\" for servers.")
		}
		return types.StringNull()
	}
	data := map[string]any{}
	if err := b.client.Get(ctx, b.item(id)+"/"+name, &data); err != nil {
		addError(diags, "Could not read the secret of the "+b.kind, err)
		return types.StringNull()
	}
	for field, value := range data {
		if text, ok := value.(string); ok && field != "id" {
			return types.StringValue(text)
		}
	}
	diags.AddError("Unexpected response from the Upwatchly API", "The response has no secret.")
	return types.StringNull()
}
