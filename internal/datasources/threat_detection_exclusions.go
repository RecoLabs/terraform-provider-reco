package datasources

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/recolabs/terraform-provider-reco/internal/client"
	"github.com/recolabs/terraform-provider-reco/internal/tfutil"
)

var (
	_ datasource.DataSource              = &threatDetectionExclusionsDataSource{}
	_ datasource.DataSourceWithConfigure = &threatDetectionExclusionsDataSource{}
)

type threatDetectionExclusionsDataSource struct {
	client *client.Client
}

func NewThreatDetectionExclusionsDataSource() datasource.DataSource {
	return &threatDetectionExclusionsDataSource{}
}

type threatDetectionExclusionsDataSourceModel struct {
	Exclusions []threatDetectionExclusionModel `tfsdk:"exclusions"`
}

type threatDetectionExclusionModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Expression  types.String `tfsdk:"expression"`
	IsGlobal    types.Bool   `tfsdk:"is_global"`
	PolicyIDs   types.List   `tfsdk:"policy_ids"`
	InstanceIDs types.List   `tfsdk:"instance_ids"`
	State       types.String `tfsdk:"state"`
	ValidUntil  types.String `tfsdk:"valid_until"`
	PolicyID    types.String `tfsdk:"policy_id"`
	PolicyName  types.String `tfsdk:"policy_name"`
	Apps        types.List   `tfsdk:"apps"`
	CreatedBy   types.String `tfsdk:"created_by"`
	CreatedAt   types.String `tfsdk:"created_at"`
	UpdatedAt   types.String `tfsdk:"updated_at"`
}

func (d *threatDetectionExclusionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_threat_detection_exclusions"
}

func (d *threatDetectionExclusionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists threat detection exclusions that suppress matching alerts. " +
			"An empty exclusions list means the tenant has no exclusions.",
		Attributes: map[string]schema.Attribute{
			"exclusions": schema.ListNestedAttribute{
				Description: "Threat detection exclusions in the tenant.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "Exclusion ID.",
						},
						attrName: schema.StringAttribute{
							Computed:    true,
							Description: "Display name of the exclusion.",
						},
						attrDescription: schema.StringAttribute{
							Computed:    true,
							Description: "Longer description shown in the Reco UI.",
						},
						"expression": schema.StringAttribute{
							Computed:    true,
							Description: "JSONata expression evaluated against each policy violation. A violation is suppressed when it evaluates to true.",
						},
						"is_global": schema.BoolAttribute{
							Computed:    true,
							Description: "Whether the exclusion applies to every threat detection policy.",
						},
						"policy_ids": schema.ListAttribute{
							Computed:    true,
							ElementType: types.StringType,
							Description: "Threat detection policy IDs this exclusion applies to.",
						},
						"instance_ids": schema.ListAttribute{
							Computed:    true,
							ElementType: types.StringType,
							Description: "Integration instances the exclusion is restricted to. Empty means every instance.",
						},
						"state": schema.StringAttribute{
							Computed:    true,
							Description: "Lifecycle state: VIOLATION_EXCLUSION_STATE_ON_PERMANENT, VIOLATION_EXCLUSION_STATE_ON_TEMPORARY, or VIOLATION_EXCLUSION_STATE_OFF.",
						},
						"valid_until": schema.StringAttribute{
							Computed:    true,
							Description: "RFC3339 timestamp when an ON_TEMPORARY exclusion turns off.",
						},
						"policy_id": schema.StringAttribute{
							Computed:    true,
							Description: "Policy ID when the exclusion targets exactly one policy.",
						},
						"policy_name": schema.StringAttribute{
							Computed:    true,
							Description: "Name of policy_id.",
						},
						attrApps: schema.ListAttribute{
							Computed:    true,
							ElementType: types.StringType,
							Description: "Applications the exclusion applies to.",
						},
						"created_by": schema.StringAttribute{
							Computed:    true,
							Description: "User who created the exclusion.",
						},
						attrCreatedAt: schema.StringAttribute{
							Computed:    true,
							Description: creationTimestampDescription,
						},
						"updated_at": schema.StringAttribute{
							Computed:    true,
							Description: "Last update timestamp.",
						},
					},
				},
			},
		},
	}
}

func (d *threatDetectionExclusionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	tfutil.SetClient(req.ProviderData, &d.client, &resp.Diagnostics)
}

func (d *threatDetectionExclusionsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	exclusions, err := d.client.ListAllExclusions(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error listing threat detection exclusions", err.Error())
		return
	}

	models := make([]threatDetectionExclusionModel, len(exclusions))
	for i := range exclusions {
		models[i] = threatDetectionExclusionModelFrom(&exclusions[i])
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &threatDetectionExclusionsDataSourceModel{Exclusions: models})...)
}

func threatDetectionExclusionModelFrom(exclusion *client.ThreatDetectionExclusion) threatDetectionExclusionModel {
	return threatDetectionExclusionModel{
		ID:          types.StringValue(exclusion.ID),
		Name:        types.StringValue(exclusion.Name),
		Description: types.StringValue(exclusion.Description),
		Expression:  types.StringValue(exclusion.Expression),
		IsGlobal:    types.BoolValue(exclusion.IsGlobal),
		PolicyIDs:   tfutil.StringSliceToList(exclusion.PolicyIDs),
		InstanceIDs: tfutil.StringSliceToList(exclusion.InstanceIDs),
		State:       types.StringValue(exclusion.State),
		ValidUntil:  tfutil.StringPtrValue(exclusion.ValidUntil),
		PolicyID:    types.StringValue(exclusion.PolicyID),
		PolicyName:  types.StringValue(exclusion.PolicyName),
		Apps:        tfutil.StringSliceToList(exclusion.Apps),
		CreatedBy:   types.StringValue(exclusion.CreatedBy),
		CreatedAt:   tfutil.StringPtrValue(exclusion.CreatedAt),
		UpdatedAt:   tfutil.StringPtrValue(exclusion.UpdatedAt),
	}
}
