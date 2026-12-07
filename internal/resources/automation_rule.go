package resources

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/recolabs/terraform-provider-reco/internal/client"
	tfutil "github.com/recolabs/terraform-provider-reco/internal/tfutil"
)

var (
	_ resource.Resource                   = &automationRuleResource{}
	_ resource.ResourceWithImportState    = &automationRuleResource{}
	_ resource.ResourceWithConfigure      = &automationRuleResource{}
	_ resource.ResourceWithValidateConfig = &automationRuleResource{}
)

const (
	attrTriggerEventType = "trigger_event_type"
	attrFilterExpression = "filter_expression"
	attrEnabled          = "enabled"
	attrActions          = "actions"
	attrActionType       = "action_type"
	attrDataSourceID     = "data_source_id"
	attrInstanceID       = "instance_id"
	attrWebhookID        = "webhook_id"
	attrRecipients       = "recipients"
	attrCCRecipients     = "cc_recipients"
	attrBCCRecipients    = "bcc_recipients"
	attrConfig           = "config"
	attrTemplateID       = "template_id"
	attrTemplateName     = "template_name"
	attrVersion          = "version"
	attrOrigin           = "origin"
	attrTriggerLabel     = "trigger_label"
	attrCreatedBy        = "created_by"
	attrUpdatedBy        = "updated_by"
	attrUpdatedAt        = "updated_at"
	attrLastStatus       = "last_status"
	attrLastRunAt        = "last_run_at"
	attrSuccessCount7d   = "success_count_7d"
	attrFailureCount7d   = "failure_count_7d"
	attrCreatedByID      = "created_by_id"
	attrUpdatedByID      = "updated_by_id"

	configMessageKey = "message"
	configSubjectKey = "subject"

	invalidActionSummary = "Invalid action"
)

var automationActionTypes = []string{
	client.AutomationActionWebhook,
	client.AutomationActionTicket,
	client.AutomationActionMessage,
}

var automationRuleActionAttrTypes = map[string]attr.Type{
	"id":              types.StringType,
	attrActionType:    types.StringType,
	attrDataSourceID:  types.StringType,
	attrInstanceID:    types.StringType,
	attrWebhookID:     types.StringType,
	attrEnabled:       types.BoolType,
	attrRecipients:    types.ListType{ElemType: types.StringType},
	attrCCRecipients:  types.ListType{ElemType: types.StringType},
	attrBCCRecipients: types.ListType{ElemType: types.StringType},
	attrConfig:        types.MapType{ElemType: types.StringType},
	attrTemplateID:    types.StringType,
	attrTemplateName:  types.StringType,
}

type automationRuleResource struct {
	client *client.Client
}

func NewAutomationRuleResource() resource.Resource {
	return &automationRuleResource{}
}

type automationRuleResourceModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Description      types.String `tfsdk:"description"`
	Enabled          types.Bool   `tfsdk:"enabled"`
	TriggerEventType types.String `tfsdk:"trigger_event_type"`
	TriggerLabel     types.String `tfsdk:"trigger_label"`
	FilterExpression types.String `tfsdk:"filter_expression"`
	Actions          types.List   `tfsdk:"actions"`
	Version          types.Int64  `tfsdk:"version"`
	Origin           types.String `tfsdk:"origin"`
	CreatedBy        types.String `tfsdk:"created_by"`
	CreatedAt        types.String `tfsdk:"created_at"`
	UpdatedBy        types.String `tfsdk:"updated_by"`
	UpdatedAt        types.String `tfsdk:"updated_at"`
	LastStatus       types.String `tfsdk:"last_status"`
	LastRunAt        types.String `tfsdk:"last_run_at"`
	SuccessCount7d   types.Int64  `tfsdk:"success_count_7d"`
	FailureCount7d   types.Int64  `tfsdk:"failure_count_7d"`
	CreatedByID      types.String `tfsdk:"created_by_id"`
	UpdatedByID      types.String `tfsdk:"updated_by_id"`
}

type automationRuleActionModel struct {
	ID            types.String `tfsdk:"id"`
	ActionType    types.String `tfsdk:"action_type"`
	DataSourceID  types.String `tfsdk:"data_source_id"`
	InstanceID    types.String `tfsdk:"instance_id"`
	WebhookID     types.String `tfsdk:"webhook_id"`
	Enabled       types.Bool   `tfsdk:"enabled"`
	Recipients    types.List   `tfsdk:"recipients"`
	CCRecipients  types.List   `tfsdk:"cc_recipients"`
	BCCRecipients types.List   `tfsdk:"bcc_recipients"`
	Config        types.Map    `tfsdk:"config"`
	TemplateID    types.String `tfsdk:"template_id"`
	TemplateName  types.String `tfsdk:"template_name"`
}

func (r *automationRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_automation_rule"
}

func (r *automationRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = automationRuleSchema()
}

func automationRuleSchema() schema.Schema {
	return schema.Schema{
		Description: "Manages a Reco automation rule. Changes to the name, description, trigger, filter or actions " +
			"use the rule update API. Turning the rule on or off uses the rule state API, so an enabled-only change " +
			"does not resend the definition. Omitting enabled leaves the rule on. Destroy deletes the rule.",
		Attributes: automationRuleAttributes(),
	}
}

func automationRuleAttributes() map[string]schema.Attribute {
	attributes := automationRuleInputAttributes()
	maps.Copy(attributes, automationRuleComputedAttributes())
	return attributes
}

func automationRuleInputAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Description: "Rule ID (stable UUID, set after create).",
			Computed:    true,
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		attrName: schema.StringAttribute{
			Description: "Display name of the rule.",
			Required:    true,
		},
		attrDescription: schema.StringAttribute{
			Description: "Longer description shown in the Reco UI. Omit to leave it empty.",
			Optional:    true,
		},
		attrEnabled: schema.BoolAttribute{
			Description: "Whether the rule runs. Defaults to true. Changing it calls the automation rule state API.",
			Optional:    true,
			Computed:    true,
			Default:     booldefault.StaticBool(true),
		},
		attrTriggerEventType: schema.StringAttribute{
			Description: "Event that runs the rule, an eventType from the automation rule trigger catalog. " +
				"For example RECO_EVENT_TYPE_NEW_POLICY_ALERT_CREATED.",
			Required: true,
		},
		attrFilterExpression: schema.StringAttribute{
			Description: "JSONata predicate an event must match, referencing catalog fields as $<id>. " +
				"Omit it to run on every event of the trigger.",
			Optional: true,
		},
		attrActions: schema.ListNestedAttribute{
			Description: "Actions to run, in order. At least one.",
			Required:    true,
			Validators:  []validator.List{listvalidator.SizeAtLeast(1)},
			NestedObject: schema.NestedAttributeObject{
				Attributes: automationRuleActionAttributes(),
			},
		},
	}
}

func automationRuleActionAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Description: "Action ID. Set after create. Sent back on update so the action keeps its run history.",
			Computed:    true,
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		attrActionType: schema.StringAttribute{
			Description: "WEBHOOK (call an automation), TICKET (open a ticket) or MESSAGE (send a Slack, Teams or email message).",
			Required:    true,
			Validators:  []validator.String{stringvalidator.OneOf(automationActionTypes...)},
		},
		attrDataSourceID: schema.StringAttribute{
			Description: "Destination of a TICKET or MESSAGE action, for example DATA_SOURCE_ID_JIRA_WRITE or " +
				"DATA_SOURCE_ID_SLACK_NOTIFICATIONS_BOT. Omit it for WEBHOOK.",
			Optional: true,
		},
		attrInstanceID: schema.StringAttribute{
			Description: "Integration instance of a TICKET or MESSAGE action. Required for Slack, Teams and ticket destinations. Omit it for email and WEBHOOK.",
			Optional:    true,
		},
		attrWebhookID: schema.StringAttribute{
			Description: "Automation a WEBHOOK action calls. Required for WEBHOOK.",
			Optional:    true,
		},
		attrEnabled: schema.BoolAttribute{
			Description: "Whether this action runs when the rule fires. Defaults to true.",
			Optional:    true,
			Computed:    true,
			Default:     booldefault.StaticBool(true),
		},
		attrRecipients: schema.ListAttribute{
			Description: "MESSAGE recipients: Slack or Teams channel IDs, or email addresses. Required for MESSAGE.",
			Optional:    true,
			ElementType: types.StringType,
		},
		attrCCRecipients: schema.ListAttribute{
			Description: "Email CC recipients.",
			Optional:    true,
			ElementType: types.StringType,
		},
		attrBCCRecipients: schema.ListAttribute{
			Description: "Email BCC recipients.",
			Optional:    true,
			ElementType: types.StringType,
		},
		attrConfig: schema.MapAttribute{
			Description: "Destination settings. MESSAGE needs message, and subject for email. " +
				"TICKET needs the ticket fields for the destination, such as project_key, issue_type and summary. " +
				"Text may use catalog fields as {{id}}. Omit it for WEBHOOK.",
			Optional:    true,
			ElementType: types.StringType,
		},
		attrTemplateID: schema.StringAttribute{
			Description: "Action template the action was built from, if any. The rule runs config, not the template.",
			Optional:    true,
		},
		attrTemplateName: schema.StringAttribute{
			Description: "Name of template_id (read-only).",
			Computed:    true,
			// Unknown computed values would make every plan look like an action change
			// and resend the definition when only enabled changed.
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
	}
}

func automationRuleComputedAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		attrTriggerLabel:   computedString("Display name of the trigger (read-only)."),
		attrVersion:        computedInt("Rule version. Increases on every change, including turning the rule on or off (read-only)."),
		attrOrigin:         computedString("How the rule was created: UI, API, MIGRATED_WEBHOOK or MIGRATED_SHARE_TRIGGER (read-only)."),
		attrCreatedBy:      computedString("Name of the user who created the rule (read-only)."),
		attrCreatedByID:    computedString("ID of the user who created the rule (read-only)."),
		attrCreatedAt:      computedStringKept("When the rule was created (read-only)."),
		attrUpdatedBy:      computedString("Name of the user who last changed the rule (read-only)."),
		attrUpdatedByID:    computedString("ID of the user who last changed the rule (read-only)."),
		attrUpdatedAt:      computedString("When the rule was last changed (read-only)."),
		attrLastStatus:     computedString("Outcome of the last run in the last 7 days: succeeded, failed, partial or skipped (read-only)."),
		attrLastRunAt:      computedString("When the last run in the last 7 days finished (read-only)."),
		attrSuccessCount7d: computedInt("Runs in the last 7 days where every action succeeded (read-only)."),
		attrFailureCount7d: computedInt("Runs in the last 7 days where at least one action failed (read-only)."),
	}
}

func computedString(description string) schema.StringAttribute {
	return schema.StringAttribute{Description: description, Computed: true}
}

func computedStringKept(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Description: description,
		Computed:    true,
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.UseStateForUnknown(),
		},
	}
}

func computedInt(description string) schema.Int64Attribute {
	return schema.Int64Attribute{Description: description, Computed: true}
}

func (r *automationRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	tfutil.SetClient(req.ProviderData, &r.client, &resp.Diagnostics)
}

func (r *automationRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg automationRuleResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateAutomationRuleConfig(ctx, &cfg, &resp.Diagnostics)
}

func (r *automationRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan automationRuleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	definition, diags := definitionFromModel(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := r.client.CreateAutomationRule(ctx, &client.CreateAutomationRuleRequest{
		Definition: definition,
		Enabled:    plannedEnabled(plan.Enabled),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating automation rule", client.ErrorDetail(err, client.TimeoutCreate, ""))
		return
	}
	plan.ID = types.StringValue(created.ID)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), plan.ID)...)
	if resp.Diagnostics.HasError() {
		return
	}

	rule, err := r.client.GetAutomationRuleByID(ctx, created.ID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading created automation rule",
			fmt.Sprintf("rule %s was created but could not be read: %s", created.ID, err),
		)
		return
	}
	resp.Diagnostics.Append(automationRuleToModel(ctx, rule, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *automationRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state automationRuleResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The list reads ClickHouse, which lags the Postgres write. Wait until the
	// listed row is at least the version already in state. A null version, as
	// on import before state is filled, does not wait for a newer row.
	minVersion := ruleVersion(state.Version)
	rule, err := r.client.AwaitAutomationRuleVersion(ctx, state.ID.ValueString(), minVersion)
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading automation rule", err.Error())
		return
	}
	resp.Diagnostics.Append(automationRuleToModel(ctx, rule, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *automationRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan automationRuleResourceModel
	var state automationRuleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID

	// Definition first, then enabled. The state endpoint bumps the version, and the
	// definition update still carries the version we read. An enabled-only change
	// does not call the definition endpoint. Each write returns the rule from
	// Postgres. The list reads ClickHouse, which can still show the previous
	// version, so the response is what goes into state. If a later call fails,
	// say which writes already landed: Terraform still has the previous state.
	definitionWritten := false
	var updated *client.AutomationRule
	if automationRuleDefinitionChanged(&plan, &state) {
		rule, diags := r.updateDefinition(ctx, &plan, &state)
		resp.Diagnostics.Append(diags...)
		if diags.HasError() {
			return
		}
		updated = rule
		definitionWritten = true
	}
	if !plan.Enabled.Equal(state.Enabled) {
		rule, err := r.client.SetAutomationRuleState(ctx, client.SetAutomationRuleStateRequest{
			ID:      state.ID.ValueString(),
			Enabled: plannedEnabled(plan.Enabled),
		})
		if err != nil {
			resp.Diagnostics.AddError("Error updating automation rule state", partialUpdateDetail(definitionWritten, false, err))
			return
		}
		updated = rule
	}
	if updated == nil {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}
	// Post-apply refresh reads the list. Wait until ClickHouse shows this
	// version so that refresh does not copy the pre-update row into state.
	if _, err := r.client.AwaitAutomationRuleVersion(ctx, updated.ID, updated.Version); err != nil {
		resp.Diagnostics.AddError("Error awaiting updated automation rule in read replica", err.Error())
		return
	}
	resp.Diagnostics.Append(automationRuleToModel(ctx, updated, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func partialUpdateDetail(definitionWritten, stateWritten bool, err error) string {
	var lead, follow string
	switch {
	case definitionWritten && stateWritten:
		lead = "The rule definition was updated and its enabled state was changed, but reading the rule back failed: "
		follow = "Terraform kept the previous state. Refresh and apply again."
	case definitionWritten:
		lead = "The rule definition was updated, but turning the rule on or off failed: "
		follow = "Terraform kept the previous state. Refresh and apply again to finish the enabled change."
	case stateWritten:
		lead = "The rule was turned on or off, but reading it back failed: "
		follow = "Terraform kept the previous state. Refresh and apply again."
	default:
		return client.ErrorDetail(err, client.TimeoutUpdate, "")
	}
	// The guidance paragraph comes from the client. Appending ErrorDetail here would repeat
	// the error text, and cutting that text off the front would depend on how it is joined.
	return lead + err.Error() + ". " + follow + client.TimeoutGuidance(err, client.TimeoutUpdate, "")
}

func (r *automationRuleResource) updateDefinition(ctx context.Context, plan, state *automationRuleResourceModel) (*client.AutomationRule, diag.Diagnostics) {
	definition, diags := definitionFromModel(ctx, plan)
	if diags.HasError() {
		return nil, diags
	}
	version := ruleVersion(state.Version)
	if version < 1 {
		current, err := r.client.AwaitAutomationRuleVersion(ctx, state.ID.ValueString(), 1)
		if err != nil {
			diags.AddError("Error reading automation rule before update", err.Error())
			return nil, diags
		}
		version = current.Version
	}
	rule, err := r.client.UpdateAutomationRule(ctx, &client.UpdateAutomationRuleRequest{
		ID:         state.ID.ValueString(),
		Definition: definition,
		Version:    version,
	})
	if err != nil {
		diags.AddError("Error updating automation rule", client.ErrorDetail(err, client.TimeoutUpdate, ""))
		return nil, diags
	}
	return rule, diags
}

func (r *automationRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state automationRuleResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	if err := r.client.DeleteAutomationRule(ctx, id); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Error deleting automation rule", client.ErrorDetail(err, client.TimeoutDelete, ""))
		return
	}
	// The list keeps the deleted row until ClickHouse catches up. Wait it out so the
	// next read, and the acceptance destroy check, do not see a rule that is already gone.
	if err := r.client.AwaitAutomationRuleDeleted(ctx, id); err != nil {
		resp.Diagnostics.AddError("Error deleting automation rule", err.Error())
	}
}

func (r *automationRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	rule, err := r.client.GetAutomationRuleByID(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Error importing automation rule", fmt.Sprintf("cannot find automation rule %q: %s", req.ID, err))
		return
	}
	var state automationRuleResourceModel
	resp.Diagnostics.Append(automationRuleToModel(ctx, rule, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func validateAutomationRuleConfig(ctx context.Context, cfg *automationRuleResourceModel, diags *diag.Diagnostics) {
	if cfg.Actions.IsNull() || cfg.Actions.IsUnknown() {
		return
	}
	var actions []automationRuleActionModel
	diags.Append(cfg.Actions.ElementsAs(ctx, &actions, false)...)
	if diags.HasError() {
		return
	}
	for i := range actions {
		validateAutomationRuleAction(ctx, i, &actions[i], diags)
	}
}

func validateAutomationRuleAction(ctx context.Context, index int, action *automationRuleActionModel, diags *diag.Diagnostics) {
	if action.ActionType.IsUnknown() || action.ActionType.IsNull() {
		return
	}
	actionPath := path.Root(attrActions).AtListIndex(index)
	switch action.ActionType.ValueString() {
	case client.AutomationActionWebhook:
		requireKnownString(diags, actionPath.AtName(attrWebhookID), action.WebhookID, "WEBHOOK actions require webhook_id, the id of an automation.")
	case client.AutomationActionTicket:
		requireKnownString(diags, actionPath.AtName(attrDataSourceID), action.DataSourceID, "TICKET actions require data_source_id.")
		requireKnownString(diags, actionPath.AtName(attrInstanceID), action.InstanceID, "TICKET actions require instance_id.")
		requireConfig(ctx, diags, actionPath, action, "")
	case client.AutomationActionMessage:
		requireKnownString(diags, actionPath.AtName(attrDataSourceID), action.DataSourceID, "MESSAGE actions require data_source_id.")
		requireRecipients(diags, actionPath, action)
		requireConfig(ctx, diags, actionPath, action, configMessageKey)
		if known, ok := knownOptionalString(action.DataSourceID); ok && known == client.DataSourceEmailNotifications {
			requireConfig(ctx, diags, actionPath, action, configSubjectKey)
		}
	}
}

func requireKnownString(diags *diag.Diagnostics, attrPath path.Path, value types.String, message string) {
	if value.IsUnknown() {
		return
	}
	if value.IsNull() || strings.TrimSpace(value.ValueString()) == "" {
		diags.AddAttributeError(attrPath, invalidActionSummary, message)
	}
}

func requireRecipients(diags *diag.Diagnostics, actionPath path.Path, action *automationRuleActionModel) {
	if action.Recipients.IsUnknown() {
		return
	}
	count, known := knownListLen(action.Recipients)
	if known && count == 0 {
		diags.AddAttributeError(actionPath.AtName(attrRecipients), invalidActionSummary, "MESSAGE actions require at least one recipient.")
	}
}

func requireConfig(ctx context.Context, diags *diag.Diagnostics, actionPath path.Path, action *automationRuleActionModel, key string) {
	if action.Config.IsUnknown() {
		return
	}
	configPath := actionPath.AtName(attrConfig)
	if action.Config.IsNull() || len(action.Config.Elements()) == 0 {
		diags.AddAttributeError(configPath, invalidActionSummary, configRequiredMessage(key))
		return
	}
	if key == "" {
		return
	}
	values := map[string]string{}
	diags.Append(action.Config.ElementsAs(ctx, &values, false)...)
	if diags.HasError() {
		return
	}
	if strings.TrimSpace(values[key]) == "" {
		diags.AddAttributeError(configPath, invalidActionSummary, configRequiredMessage(key))
	}
}

func configRequiredMessage(key string) string {
	switch key {
	case configMessageKey:
		return "MESSAGE actions require config.message."
	case configSubjectKey:
		return "Email MESSAGE actions require config.subject."
	default:
		return "TICKET actions require config, the ticket fields for the destination."
	}
}

func knownOptionalString(value types.String) (string, bool) {
	if value.IsUnknown() {
		return "", false
	}
	if value.IsNull() {
		return "", true
	}
	return value.ValueString(), true
}

func automationRuleDefinitionChanged(plan, state *automationRuleResourceModel) bool {
	return !plan.Name.Equal(state.Name) ||
		!plan.Description.Equal(state.Description) ||
		!plan.TriggerEventType.Equal(state.TriggerEventType) ||
		!plan.FilterExpression.Equal(state.FilterExpression) ||
		!plan.Actions.Equal(state.Actions)
}

func plannedEnabled(value types.Bool) bool {
	if value.IsNull() || value.IsUnknown() {
		return true
	}
	return value.ValueBool()
}

func ruleVersion(value types.Int64) int32 {
	if value.IsNull() || value.IsUnknown() {
		return 0
	}
	return int32(value.ValueInt64())
}

func definitionFromModel(ctx context.Context, model *automationRuleResourceModel) (client.AutomationRuleDefinition, diag.Diagnostics) {
	actions, diags := actionsFromModel(ctx, model.Actions)
	return client.AutomationRuleDefinition{
		Name:             model.Name.ValueString(),
		Description:      model.Description.ValueString(),
		TriggerEventType: model.TriggerEventType.ValueString(),
		FilterExpression: model.FilterExpression.ValueString(),
		Actions:          actions,
	}, diags
}

func actionsFromModel(ctx context.Context, list types.List) ([]client.AutomationRuleAction, diag.Diagnostics) {
	if list.IsNull() || list.IsUnknown() {
		return nil, nil
	}
	var models []automationRuleActionModel
	diags := list.ElementsAs(ctx, &models, false)
	if diags.HasError() {
		return nil, diags
	}
	actions := make([]client.AutomationRuleAction, len(models))
	for i := range models {
		action, actionDiags := actionFromModel(ctx, &models[i])
		diags.Append(actionDiags...)
		actions[i] = action
	}
	return actions, diags
}

func actionFromModel(ctx context.Context, model *automationRuleActionModel) (client.AutomationRuleAction, diag.Diagnostics) {
	config, diags := configFromMap(ctx, model.Config)
	enabled := plannedEnabled(model.Enabled)
	action := client.AutomationRuleAction{
		ActionType:    model.ActionType.ValueString(),
		DataSourceID:  model.DataSourceID.ValueString(),
		InstanceID:    model.InstanceID.ValueString(),
		WebhookID:     model.WebhookID.ValueString(),
		Config:        config,
		Enabled:       &enabled,
		Recipients:    tfutil.ListToStringSlice(model.Recipients),
		CCRecipients:  tfutil.ListToStringSlice(model.CCRecipients),
		BCCRecipients: tfutil.ListToStringSlice(model.BCCRecipients),
		TemplateID:    model.TemplateID.ValueString(),
	}
	if id, ok := knownOptionalString(model.ID); ok && id != "" {
		action.ID = id
	}
	return action, diags
}

func configFromMap(ctx context.Context, value types.Map) (map[string]any, diag.Diagnostics) {
	if value.IsNull() || value.IsUnknown() {
		return nil, nil
	}
	raw := map[string]string{}
	diags := value.ElementsAs(ctx, &raw, false)
	if diags.HasError() || len(raw) == 0 {
		return nil, diags
	}
	config := make(map[string]any, len(raw))
	for key, item := range raw {
		config[key] = item
	}
	return config, diags
}

func automationRuleToModel(ctx context.Context, rule *client.AutomationRule, model *automationRuleResourceModel) diag.Diagnostics {
	model.ID = types.StringValue(rule.ID)
	model.Name = types.StringValue(rule.Name)
	model.Description = syncOptionalString(model.Description, rule.Description)
	model.Enabled = types.BoolValue(rule.Enabled)
	model.TriggerEventType = types.StringValue(rule.TriggerEventType)
	model.TriggerLabel = nullIfEmpty(rule.TriggerLabel)
	model.FilterExpression = syncOptionalString(model.FilterExpression, rule.FilterExpression)
	actions, diags := actionsToValue(ctx, model.Actions, rule.Actions)
	model.Actions = actions
	model.Version = types.Int64Value(int64(rule.Version))
	model.Origin = nullIfEmpty(rule.Origin)
	model.CreatedBy = nullIfEmpty(rule.CreatedBy)
	model.CreatedAt = tfutil.StringPtrValue(rule.CreatedAt)
	model.UpdatedBy = nullIfEmpty(rule.UpdatedBy)
	model.UpdatedAt = tfutil.StringPtrValue(rule.UpdatedAt)
	model.LastStatus = nullIfEmpty(rule.LastStatus)
	model.LastRunAt = tfutil.StringPtrValue(rule.LastRunAt)
	model.SuccessCount7d = types.Int64Value(int64(rule.SuccessCount7d))
	model.FailureCount7d = types.Int64Value(int64(rule.FailureCount7d))
	model.CreatedByID = nullIfEmpty(rule.CreatedByID)
	model.UpdatedByID = nullIfEmpty(rule.UpdatedByID)
	return diags
}

func actionsToValue(ctx context.Context, prior types.List, actions []client.AutomationRuleAction) (types.List, diag.Diagnostics) {
	objectType := types.ObjectType{AttrTypes: automationRuleActionAttrTypes}
	priors, diags := priorActionModels(ctx, prior)
	if diags.HasError() {
		return types.ListNull(objectType), diags
	}
	models := make([]automationRuleActionModel, len(actions))
	for i := range actions {
		var previous *automationRuleActionModel
		if i < len(priors) {
			previous = &priors[i]
		}
		actionModel, actionDiags := actionToModel(&actions[i], previous)
		diags.Append(actionDiags...)
		models[i] = actionModel
	}
	if diags.HasError() {
		return types.ListNull(objectType), diags
	}
	list, listDiags := types.ListValueFrom(ctx, objectType, models)
	diags.Append(listDiags...)
	return list, diags
}

func priorActionModels(ctx context.Context, list types.List) ([]automationRuleActionModel, diag.Diagnostics) {
	if list.IsNull() || list.IsUnknown() {
		return nil, nil
	}
	var models []automationRuleActionModel
	diags := list.ElementsAs(ctx, &models, false)
	return models, diags
}

func actionToModel(action *client.AutomationRuleAction, prior *automationRuleActionModel) (automationRuleActionModel, diag.Diagnostics) {
	model := automationRuleActionModel{}
	if prior != nil {
		model = *prior
	}
	model.ID = nullIfEmpty(action.ID)
	model.ActionType = types.StringValue(action.ActionType)
	model.DataSourceID = syncOptionalString(model.DataSourceID, action.DataSourceID)
	model.InstanceID = syncOptionalString(model.InstanceID, action.InstanceID)
	model.WebhookID = syncOptionalString(model.WebhookID, action.WebhookID)
	model.Enabled = types.BoolValue(actionEnabled(action.Enabled))
	model.Recipients = syncOptionalList(model.Recipients, action.Recipients)
	model.CCRecipients = syncOptionalList(model.CCRecipients, action.CCRecipients)
	model.BCCRecipients = syncOptionalList(model.BCCRecipients, action.BCCRecipients)
	config, err := syncOptionalConfig(model.Config, action.Config)
	var diags diag.Diagnostics
	if err != nil {
		diags.AddError("Error reading automation rule action", err.Error())
	}
	model.Config = config
	model.TemplateID = syncOptionalString(model.TemplateID, action.TemplateID)
	model.TemplateName = nullIfEmpty(action.TemplateName)
	return model, diags
}

func actionEnabled(value *bool) bool {
	if value == nil {
		return true
	}
	return *value
}

func nullIfEmpty(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func syncOptionalConfig(prior types.Map, api map[string]any) (types.Map, error) {
	if prior.IsUnknown() || prior.ElementType(context.Background()) == nil {
		prior = types.MapNull(types.StringType)
	}
	if len(api) == 0 {
		if prior.IsNull() || len(prior.Elements()) == 0 {
			return prior, nil
		}
		return types.MapNull(types.StringType), nil
	}
	values := make(map[string]attr.Value, len(api))
	for key, raw := range api {
		text, ok := raw.(string)
		if !ok {
			return types.MapNull(types.StringType), fmt.Errorf("config key %q is not a string", key)
		}
		values[key] = types.StringValue(text)
	}
	return types.MapValueMust(types.StringType, values), nil
}
