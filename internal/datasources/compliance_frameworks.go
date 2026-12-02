package datasources

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/recolabs/terraform-provider-reco/internal/client"
	"github.com/recolabs/terraform-provider-reco/internal/tfutil"
)

var (
	_ datasource.DataSource              = &complianceFrameworksDataSource{}
	_ datasource.DataSourceWithConfigure = &complianceFrameworksDataSource{}
)

type complianceFrameworksDataSource struct {
	client *client.Client
}

func NewComplianceFrameworksDataSource() datasource.DataSource {
	return &complianceFrameworksDataSource{}
}

type complianceFrameworksDataSourceModel struct {
	ComplianceFrameworks []complianceFrameworkModel `tfsdk:"compliance_frameworks"`
}

type complianceFrameworkModel struct {
	ID          types.String `tfsdk:"id"`
	Title       types.String `tfsdk:"title"`
	Description types.String `tfsdk:"description"`
	Version     types.String `tfsdk:"version"`
	Type        types.String `tfsdk:"type"`
	IsCustom    types.Bool   `tfsdk:"is_custom"`
	IsActive    types.Bool   `tfsdk:"is_active"`
	Controls    types.List   `tfsdk:"controls"`
	CreatedAt   types.String `tfsdk:"created_at"`
	UpdatedAt   types.String `tfsdk:"updated_at"`
}

func (d *complianceFrameworksDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_compliance_frameworks"
}

func (d *complianceFrameworksDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists compliance frameworks. The list returns framework metadata only, so each framework's controls attribute is an empty list.",
		Attributes: map[string]schema.Attribute{
			"compliance_frameworks": schema.ListNestedAttribute{
				Description: "Compliance frameworks in the tenant. Empty when the tenant has none.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: complianceFrameworkAttributes(),
				},
			},
		},
	}
}

func complianceFrameworkAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Computed:    true,
			Description: "Compliance framework ID (UUID).",
		},
		attrTitle: schema.StringAttribute{
			Computed:    true,
			Description: "Framework display name.",
		},
		attrDescription: schema.StringAttribute{
			Computed:    true,
			Description: "Longer description shown in the Reco UI.",
		},
		"version": schema.StringAttribute{
			Computed:    true,
			Description: "Framework version string, e.g. `2024.1`.",
		},
		"type": schema.StringAttribute{
			Computed:    true,
			Description: "Free-text framework type.",
		},
		"is_custom": schema.BoolAttribute{
			Computed:    true,
			Description: "Whether the framework was created for the tenant. False for frameworks shipped with Reco.",
		},
		"is_active": schema.BoolAttribute{
			Computed:    true,
			Description: "Whether the framework is active.",
		},
		"controls": complianceFrameworkControlsAttribute(),
		attrCreatedAt: schema.StringAttribute{
			Computed:    true,
			Description: "When the framework was created.",
		},
		"updated_at": schema.StringAttribute{
			Computed:    true,
			Description: "When the framework was last updated.",
		},
	}
}

// complianceFrameworkControlsAttribute matches reco_compliance_framework.controls. The list endpoint
// does not return control trees, so Read always sets an empty list.
func complianceFrameworkControlsAttribute() schema.ListNestedAttribute {
	return schema.ListNestedAttribute{
		Description: "Controls in the framework. Always empty: the compliance frameworks list does not include control trees. " +
			"The nested attributes match reco_compliance_framework.",
		Computed: true,
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"control_id": schema.StringAttribute{
					Computed:    true,
					Description: "Control identifier within the framework, e.g. `CC6.1`.",
				},
				attrTitle: schema.StringAttribute{
					Computed:    true,
					Description: "Control display name.",
				},
				attrDescription: schema.StringAttribute{
					Computed:    true,
					Description: "Control description.",
				},
				"parent_control_id": schema.StringAttribute{
					Computed:    true,
					Description: "`control_id` of the parent control, when this control is nested under another.",
				},
				"related_policy_ids": schema.SetAttribute{
					Computed:    true,
					ElementType: types.StringType,
					Description: "IDs of the posture checks mapped to this control.",
				},
				"manual": schema.BoolAttribute{
					Computed:    true,
					Description: "Whether the control is evaluated manually.",
				},
				"skipped": schema.BoolAttribute{
					Computed:    true,
					Description: "Whether the control is skipped.",
				},
			},
		},
	}
}

func (d *complianceFrameworksDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	tfutil.SetClient(req.ProviderData, &d.client, &resp.Diagnostics)
}

func (d *complianceFrameworksDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError(
			"Missing API credentials",
			"The Reco provider has no API client. Set the api_key and base_url provider attributes, or the RECO_API_KEY and RECO_BASE_URL environment variables.",
		)
		return
	}

	frameworks, err := d.client.ListAllComplianceFrameworks(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error listing compliance frameworks", err.Error())
		return
	}

	models := make([]complianceFrameworkModel, len(frameworks))
	for i := range frameworks {
		f := &frameworks[i]
		models[i] = complianceFrameworkModel{
			ID:          types.StringValue(f.ID),
			Title:       types.StringValue(f.Title),
			Description: types.StringValue(f.Description),
			Version:     types.StringValue(f.Version),
			Type:        types.StringValue(f.Type),
			IsCustom:    types.BoolValue(f.IsCustom),
			IsActive:    types.BoolValue(f.IsActive),
			Controls:    emptyComplianceControls(),
			CreatedAt:   types.StringValue(f.CreatedAt),
			UpdatedAt:   types.StringValue(f.UpdatedAt),
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &complianceFrameworksDataSourceModel{ComplianceFrameworks: models})...)
}

func emptyComplianceControls() types.List {
	return types.ListValueMust(types.ObjectType{AttrTypes: map[string]attr.Type{
		"control_id":         types.StringType,
		attrTitle:            types.StringType,
		attrDescription:      types.StringType,
		"parent_control_id":  types.StringType,
		"related_policy_ids": types.SetType{ElemType: types.StringType},
		"manual":             types.BoolType,
		"skipped":            types.BoolType,
	}}, []attr.Value{})
}
